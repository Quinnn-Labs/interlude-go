package interlude

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Signing end users in from a server (ADR-0054).

var sessionJSON = map[string]any{
	"access_token": "access.jwt", "refresh_token": "refresh-1", "expires_in": 900,
	"user": map[string]any{
		"id": "eu_1", "project_id": "proj_1", "email": "ada@example.com", "display_name": "Ada",
		"avatar_url": nil, "email_verified": false, "last_sign_in_at": nil,
		"disabled_at": nil, "created_at": "2026-11-01T09:00:00Z",
	},
}

func sessionAPI(t *testing.T) *fakeAPI {
	return newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, sessionJSON, nil) })
}

func TestSignInReturnsTheSessionWithThePublishableKeyOnly(t *testing.T) {
	api := sessionAPI(t)

	s, err := serverClient(api, WithPublishableKey(testPublishableKey)).Auth.SignIn(context.Background(), "ada@example.com", "pw")
	if err != nil {
		t.Fatal(err)
	}

	got := api.last(t)
	if got.Method != http.MethodPost || got.Path != "/projects/proj_1/auth/login" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	if b := jsonBody(t, got.Body); b["email"] != "ada@example.com" || b["password"] != "pw" {
		t.Errorf("body = %v", b)
	}
	// With no client IP, nothing is vouched for, so the secret key stays home.
	h := got.Header
	if h.Get("X-Publishable-Key") != testPublishableKey || h.Get("X-API-Key") != "" || h.Get("X-End-User-Ip") != "" {
		t.Errorf("headers = %v", h)
	}
	if s.AccessToken != "access.jwt" || s.RefreshToken != "refresh-1" || s.ExpiresIn != 900 || s.User.ID != "eu_1" {
		t.Errorf("session = %+v", s)
	}
}

func TestWithClientIPSendsTheAPIKeyToVouchForIt(t *testing.T) {
	api := sessionAPI(t)
	c := serverClient(api, WithPublishableKey(testPublishableKey))

	if _, err := c.Auth.SignUp(context.Background(), SignUpParams{Email: "ada@example.com", Password: "pw", DisplayName: "Ada"},
		WithClientIP(" 198.51.100.7 ")); err != nil {
		t.Fatal(err)
	}

	got := api.last(t)
	if got.Path != "/projects/proj_1/auth/register" {
		t.Errorf("path = %q", got.Path)
	}
	if b := jsonBody(t, got.Body); b["display_name"] != "Ada" {
		t.Errorf("body = %v", b)
	}
	h := got.Header
	if h.Get("X-End-User-Ip") != "198.51.100.7" || h.Get("X-API-Key") != testAPIKey || h.Get("X-Publishable-Key") != testPublishableKey {
		t.Errorf("headers = %v", h)
	}
}

func TestWithClientIPNeedsTheAPIKey(t *testing.T) {
	api := sessionAPI(t)
	c := NewClient(WithProjectID("proj_1"), WithPublishableKey(testPublishableKey), WithBaseURL(api.URL))

	_, err := c.Auth.SignIn(context.Background(), "a@b.c", "pw", WithClientIP("198.51.100.7"))
	if e := asInterludeError(t, err); e.Code != "api_key_required" {
		t.Fatalf("code = %q", e.Code)
	}
	if len(api.all()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestTheOtherAuthCallsReachTheirRoutes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(*Client) error
		path string
		body map[string]any
	}{
		{"refresh", func(c *Client) error { _, err := c.Auth.RefreshSession(ctx, "refresh-1"); return err },
			"/projects/proj_1/auth/refresh", map[string]any{"refresh_token": "refresh-1"}},
		{"sign out", func(c *Client) error { return c.Auth.SignOut(ctx, "refresh-1") },
			"/projects/proj_1/auth/logout", map[string]any{"refresh_token": "refresh-1"}},
		{"reset request", func(c *Client) error { return c.Auth.RequestPasswordReset(ctx, "ada@example.com") },
			"/projects/proj_1/auth/password-reset/request", map[string]any{"email": "ada@example.com"}},
		{"reset", func(c *Client) error {
			return c.Auth.ResetPassword(ctx, ResetPasswordParams{Email: "ada@example.com", Code: "123456", Password: "new"})
		}, "/projects/proj_1/auth/password-reset/confirm", map[string]any{"email": "ada@example.com", "code": "123456", "password": "new"}},
		{"complete", func(c *Client) error { _, err := c.Auth.CompleteSignIn(ctx, "code-1", "verifier-1"); return err },
			"/projects/proj_1/auth/exchange", map[string]any{"code": "code-1", "code_verifier": "verifier-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := sessionAPI(t)
			if err := tc.call(serverClient(api, WithPublishableKey(testPublishableKey))); err != nil {
				t.Fatal(err)
			}
			got := api.last(t)
			if got.Path != tc.path {
				t.Errorf("path = %q", got.Path)
			}
			b := jsonBody(t, got.Body)
			for k, v := range tc.body {
				if b[k] != v {
					t.Errorf("body[%s] = %v, want %v", k, b[k], v)
				}
			}
		})
	}
}

func TestEmailVerificationActsAsTheUser(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if strings.HasSuffix(r.URL.Path, "/request") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		answer(w, 200, map[string]any{"id": "eu_1", "project_id": "proj_1", "email_verified": true, "created_at": "2026-11-01T09:00:00Z"}, nil)
	})
	user := serverClient(api, WithPublishableKey(testPublishableKey)).AsUser("Bearer user.jwt")

	if err := user.RequestEmailVerification(context.Background(), WithClientIP("198.51.100.7")); err != nil {
		t.Fatal(err)
	}
	got := api.last(t)
	if got.Path != "/projects/proj_1/auth/verify-email/request" || got.Header.Get("Authorization") != "Bearer user.jwt" ||
		got.Header.Get("X-End-User-Ip") != "198.51.100.7" {
		t.Errorf("request = %s %v", got.Path, got.Header)
	}

	u, err := user.VerifyEmail(context.Background(), "123456")
	if err != nil {
		t.Fatal(err)
	}
	if got := api.last(t); got.Path != "/projects/proj_1/auth/verify-email/confirm" || jsonBody(t, got.Body)["code"] != "123456" {
		t.Errorf("confirm = %s %s", got.Path, got.Body)
	}
	if !u.EmailVerified {
		t.Errorf("user = %+v", u)
	}
}

func TestStartSignInBuildsAPKCEURLWithoutARequest(t *testing.T) {
	api := sessionAPI(t)
	c := serverClient(api, WithPublishableKey(testPublishableKey))

	start, err := c.Auth.StartSignIn(ProviderGoogle, "https://app.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if len(api.all()) != 0 {
		t.Fatal("StartSignIn sent a request")
	}

	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/projects/proj_1/auth/google" || !strings.HasPrefix(start.URL, api.URL) {
		t.Errorf("url = %s", start.URL)
	}
	q := u.Query()
	sum := sha256.Sum256([]byte(start.CodeVerifier))
	if q.Get("publishable_key") != testPublishableKey || q.Get("redirect_uri") != "https://app.example.com/auth/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Errorf("query = %v", q)
	}
	// The verifier and the secret key never go in the URL.
	if len(start.CodeVerifier) != 43 || strings.Contains(start.URL, start.CodeVerifier) || strings.Contains(start.URL, testAPIKey) {
		t.Errorf("verifier %q, url %s", start.CodeVerifier, start.URL)
	}

	again, _ := c.Auth.StartSignIn(ProviderGoogle, "https://app.example.com/auth/callback")
	if again.CodeVerifier == start.CodeVerifier {
		t.Error("two sign-ins share a verifier")
	}
}

func TestStartSignInRefusesWhatCannotWork(t *testing.T) {
	c := NewClient(WithProjectID("proj_1"), WithPublishableKey(testPublishableKey))
	for _, tc := range []struct {
		provider Provider
		redirect string
		code     string
	}{
		{"facebook", "https://app.example.com/cb", "invalid_provider"},
		{ProviderApple, " ", "redirect_required"},
	} {
		_, err := c.Auth.StartSignIn(tc.provider, tc.redirect)
		if e := asInterludeError(t, err); e.Code != tc.code {
			t.Errorf("%s: code = %q", tc.provider, e.Code)
		}
	}
	_, err := NewClient(WithProjectID("proj_1")).Auth.StartSignIn(ProviderGitHub, "https://app.example.com/cb")
	if e := asInterludeError(t, err); e.Code != "publishable_key_required" {
		t.Errorf("code = %q", e.Code)
	}
}

func TestDeleteAccountDeletesTheUsersOwnAccount(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.WriteHeader(http.StatusNoContent)
	})
	user := serverClient(api, WithPublishableKey(testPublishableKey)).AsUser("Bearer user.jwt")

	if err := user.DeleteAccount(context.Background(), WithClientIP("198.51.100.7")); err != nil {
		t.Fatal(err)
	}
	got := api.last(t)
	if got.Method != http.MethodDelete || got.Path != "/projects/proj_1/auth/me" ||
		got.Header.Get("Authorization") != "Bearer user.jwt" ||
		got.Header.Get("X-Publishable-Key") != testPublishableKey ||
		got.Header.Get("X-End-User-Ip") != "198.51.100.7" {
		t.Errorf("request = %s %s %v", got.Method, got.Path, got.Header)
	}

	err := serverClient(api, WithPublishableKey(testPublishableKey)).AsUser("").DeleteAccount(context.Background())
	var ierr *Error
	if !errors.As(err, &ierr) || ierr.Code != "access_token_required" {
		t.Errorf("without a token: %v", err)
	}
}
