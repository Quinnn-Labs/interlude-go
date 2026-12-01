package interlude

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
)

// fakeAuth serves /auth/login, /auth/refresh, /auth/logout, /auth/me and
// /projects. Only the latest access token is accepted, and every refresh must
// present the latest refresh token, as the real API's rotation demands.
type fakeAuth struct {
	mu            sync.Mutex
	expiresIn     int
	issued        int
	validAccess   string
	refreshStatus int
}

func (f *fakeAuth) issue(w http.ResponseWriter) {
	f.issued++
	f.validAccess = fmt.Sprintf("access-%d", f.issued)
	answer(w, 200, map[string]any{
		"access_token":  f.validAccess,
		"refresh_token": fmt.Sprintf("refresh-%d", f.issued),
		"expires_in":    f.expiresIn,
		"account_id":    "acc_1",
	}, nil)
}

func (f *fakeAuth) start(t *testing.T) *fakeAPI {
	return newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/auth/login":
			f.issue(w)
		case "/auth/refresh":
			if f.refreshStatus != 0 {
				refuse(w, f.refreshStatus, "invalid_token", nil)
				return
			}
			if got := jsonBody(t, body)["refresh_token"]; got != fmt.Sprintf("refresh-%d", f.issued) {
				t.Errorf("refresh presented %v, a token already rotated away", got)
				refuse(w, 401, "invalid_token", nil)
				return
			}
			f.issue(w)
		case "/auth/logout":
			w.WriteHeader(204)
		default:
			if r.Header.Get("Authorization") != "Bearer "+f.validAccess {
				refuse(w, 401, "invalid_token", nil)
				return
			}
			if r.URL.Path == "/auth/me" {
				answer(w, 200, map[string]any{"account_id": "acc_1", "email": "dev@example.com"}, nil)
				return
			}
			answer(w, 200, []any{}, nil)
		}
	})
}

func (f *fakeAuth) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func signedIn(t *testing.T, f *fakeAuth) (*Client, *fakeAPI) {
	t.Helper()
	api := f.start(t)
	client := NewClient(WithBaseURL(api.URL))
	acc, err := client.Account.SignIn(context.Background(), "dev@example.com", "pw")
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	if acc.AccountID != "acc_1" || acc.Email != "dev@example.com" {
		t.Fatalf("account = %+v", acc)
	}
	return client, api
}

func countPath(paths []string, p string) int {
	n := 0
	for _, x := range paths {
		if x == p {
			n++
		}
	}
	return n
}

func TestSignInAuthorisesLaterCalls(t *testing.T) {
	client, api := signedIn(t, &fakeAuth{expiresIn: 900})

	if _, err := client.Projects.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(api.paths()); got != "[/auth/login /auth/me /projects]" {
		t.Errorf("paths = %s", got)
	}
}

func TestATableTakenBeforeSignInUsesTheSession(t *testing.T) {
	f := &fakeAuth{expiresIn: 900}
	api := f.start(t)
	client := NewClient(WithProjectID("proj_1"), WithBaseURL(api.URL))
	table := client.Table("todos")
	if _, err := client.Account.SignIn(context.Background(), "dev@example.com", "pw"); err != nil {
		t.Fatal(err)
	}

	if _, err := table.List(context.Background(), nil); err != nil {
		t.Fatalf("List: %v", err)
	}
}

func TestATokenNearExpiryIsRefreshedBeforeItIsSent(t *testing.T) {
	f := &fakeAuth{expiresIn: 900}
	client, api := signedIn(t, f)
	// Make the current token look stale, as it would minutes later.
	client.Account.mu.Lock()
	client.Account.expiresAt = client.Account.expiresAt.Add(-899 * 1e9)
	client.Account.mu.Unlock()
	before := len(api.all())

	if _, err := client.Projects.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(api.paths()[before:]); got != "[/auth/refresh /projects]" {
		t.Errorf("paths = %s", got)
	}
}

func TestARefusedTokenIsRenewedAndTheRequestSentOnceMore(t *testing.T) {
	f := &fakeAuth{expiresIn: 900}
	client, api := signedIn(t, f)
	f.set(func() { f.validAccess = "revoked-early" })
	before := len(api.all())

	if _, err := client.Projects.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(api.paths()[before:]); got != "[/projects /auth/refresh /projects]" {
		t.Errorf("paths = %s", got)
	}
}

func TestARefusedRefreshTokenEndsTheSession(t *testing.T) {
	f := &fakeAuth{expiresIn: 1}
	client, _ := signedIn(t, f)
	f.set(func() { f.refreshStatus = 401 })

	_, err := client.Projects.List(context.Background())

	if e := asInterludeError(t, err); e.StatusCode != 401 {
		t.Errorf("error = %+v", e)
	}
	if client.Account.SignedIn() {
		t.Error("still signed in after the refresh token was refused")
	}
}

func TestAFailedRefreshForAnyOtherReasonKeepsTheSession(t *testing.T) {
	f := &fakeAuth{expiresIn: 1}
	client, _ := signedIn(t, f)
	f.set(func() { f.refreshStatus = 503 })

	_, err := client.Projects.List(context.Background())

	if e := asInterludeError(t, err); e.StatusCode != 503 {
		t.Errorf("error = %+v", e)
	}
	if !client.Account.SignedIn() {
		t.Error("a 503 ended the session")
	}
}

func TestConcurrentCallersShareOneRefresh(t *testing.T) {
	f := &fakeAuth{expiresIn: 1}
	client, api := signedIn(t, f)
	// Tokens issued from now on stay fresh; only the current one is stale.
	f.set(func() { f.expiresIn = 900 })
	before := len(api.all())

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.Projects.List(context.Background()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := countPath(api.paths()[before:], "/auth/refresh"); n != 1 {
		t.Errorf("%d refreshes, want 1", n)
	}
}

func TestSignOutTellsTheServerAndForgetsTheSession(t *testing.T) {
	client, api := signedIn(t, &fakeAuth{expiresIn: 900})

	client.Account.SignOut(context.Background())

	if p := api.paths(); p[len(p)-1] != "/auth/logout" {
		t.Errorf("paths = %v", p)
	}
	_, err := client.Projects.List(context.Background())
	if e := asInterludeError(t, err); e.Code != "access_token_required" {
		t.Errorf("code = %q", e.Code)
	}
}

func TestAStaticAccessTokenIsNeverRefreshed(t *testing.T) {
	api := (&fakeAuth{expiresIn: 900}).start(t)

	_, err := NewClient(WithAccessToken("stale"), WithBaseURL(api.URL)).Projects.List(context.Background())

	if e := asInterludeError(t, err); e.StatusCode != 401 {
		t.Errorf("error = %+v", e)
	}
	if countPath(api.paths(), "/auth/refresh") != 0 {
		t.Error("a static token was refreshed")
	}
}
