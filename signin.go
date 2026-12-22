package interlude

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// Signing your app's users in from your server, for apps whose server is the
// only code that talks to Interlude: server-rendered pages, htmx, a form that
// posts to Go (ADR-0054).
//
// Every call returns the session and keeps nothing: one Client serves many
// users, so the session is yours to store, typically in an HttpOnly, Secure,
// SameSite=Lax cookie. Act as the user afterwards with
// client.AsUser(session.AccessToken).
//
// Each call takes WithClientIP(the user's address). Pass it: without it every
// user of your app shares your server's rate-limit budget, so a few failed
// logins by anyone lock everyone out. It needs WithAPIKey on the client.

// Session is a signed-in user's tokens. Keep the refresh token where the
// browser's scripts cannot read it.
type Session struct {
	AccessToken  string  `json:"access_token"`
	RefreshToken string  `json:"refresh_token"`
	ExpiresIn    int64   `json:"expires_in"` // seconds until AccessToken expires
	User         EndUser `json:"user"`
}

// SignUpParams is a new user's email and password, and an optional name.
type SignUpParams struct {
	Email       string
	Password    string
	DisplayName string
}

// ResetPasswordParams sets a new password with the code from the reset email.
type ResetPasswordParams struct {
	Email    string
	Code     string
	Password string
}

// Provider is a sign-in provider for StartSignIn.
type Provider string

const (
	ProviderGoogle Provider = "google"
	ProviderGitHub Provider = "github"
	ProviderApple  Provider = "apple"
)

// ProviderSignIn is a provider sign-in your server has started: send the
// browser to URL, and keep CodeVerifier for CompleteSignIn.
type ProviderSignIn struct {
	URL string
	// CodeVerifier proves the code that comes back is this sign-in's. Keep it
	// on your server, in the user's session or a short-lived HttpOnly cookie,
	// and never put it in a URL.
	CodeVerifier string
}

// AuthOption adjusts one end-user auth call.
type AuthOption func(*authOptions)

type authOptions struct {
	clientIP string
}

// WithClientIP says which address the user is signing in from, so they keep
// their own rate-limit budget and their session shows where it came from.
// Pass the address your server sees for the user's request; behind your own
// proxy, the one your proxy reports. Needs WithAPIKey on the client: only the
// project's secret key may vouch for an address.
func WithClientIP(ip string) AuthOption {
	return func(o *authOptions) { o.clientIP = strings.TrimSpace(ip) }
}

// SignUp creates a user with an email and password and signs them in.
func (s *AuthService) SignUp(ctx context.Context, p SignUpParams, opts ...AuthOption) (*Session, error) {
	body := map[string]any{"email": p.Email, "password": p.Password, "display_name": nil}
	if p.DisplayName != "" {
		body["display_name"] = p.DisplayName
	}
	return s.session(ctx, "/register", body, opts)
}

// SignIn signs a user in with their email and password. A wrong email or
// password fails with StatusCode 401.
func (s *AuthService) SignIn(ctx context.Context, email, password string, opts ...AuthOption) (*Session, error) {
	return s.session(ctx, "/login", map[string]any{"email": email, "password": password}, opts)
}

// RefreshSession trades a refresh token for a new session. The old refresh
// token stops working, so store the new one.
func (s *AuthService) RefreshSession(ctx context.Context, refreshToken string, opts ...AuthOption) (*Session, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, sdkError("refresh_token_required", "a refresh token is required")
	}
	return s.session(ctx, "/refresh", map[string]any{"refresh_token": refreshToken}, opts)
}

// SignOut ends the session the refresh token belongs to. Its access token
// still works until it expires, so also clear it from wherever you keep it.
func (s *AuthService) SignOut(ctx context.Context, refreshToken string, opts ...AuthOption) error {
	if strings.TrimSpace(refreshToken) == "" {
		return sdkError("refresh_token_required", "a refresh token is required")
	}
	return s.post(ctx, "/logout", map[string]any{"refresh_token": refreshToken}, nil, opts)
}

// RequestPasswordReset emails a reset code to the address, if it has a
// password account. It answers the same either way, so it cannot reveal who
// has an account: tell the user "if that address has an account, a code is
// on its way".
func (s *AuthService) RequestPasswordReset(ctx context.Context, email string, opts ...AuthOption) error {
	return s.post(ctx, "/password-reset/request", map[string]any{"email": email}, nil, opts)
}

// ResetPassword sets a new password with the emailed code. Every session the
// user had is signed out; sign them in again with the new password.
func (s *AuthService) ResetPassword(ctx context.Context, p ResetPasswordParams, opts ...AuthOption) error {
	return s.post(ctx, "/password-reset/confirm",
		map[string]any{"email": p.Email, "code": p.Code, "password": p.Password}, nil, opts)
}

// StartSignIn begins a Google, GitHub or Apple sign-in. It makes no request:
// redirect the user's browser to the returned URL and keep its CodeVerifier.
// The provider sends the user back to redirectTo with ?code=…; pass that code
// and the verifier to CompleteSignIn.
//
// redirectTo is a page on your server, and must be on the project's allowed
// sites (localhost is always allowed).
func (s *AuthService) StartSignIn(provider Provider, redirectTo string) (*ProviderSignIn, error) {
	projectID, err := s.c.requireProjectID("Auth")
	if err != nil {
		return nil, err
	}
	publishableKey, err := s.c.requirePublishableKey("Auth")
	if err != nil {
		return nil, err
	}
	switch provider {
	case ProviderGoogle, ProviderGitHub, ProviderApple:
	default:
		return nil, sdkError("invalid_provider", `the provider must be "google", "github" or "apple"`)
	}
	if strings.TrimSpace(redirectTo) == "" {
		return nil, sdkError("redirect_required", "StartSignIn needs the page to return to")
	}

	verifier, err := newCodeVerifier()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"publishable_key":       {publishableKey},
		"redirect_uri":          {redirectTo},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	return &ProviderSignIn{
		URL:          s.c.t.baseURL + "/projects/" + segment(projectID) + "/auth/" + string(provider) + "?" + query.Encode(),
		CodeVerifier: verifier,
	}, nil
}

// CompleteSignIn finishes a provider sign-in: the code from the page the
// provider returned to, and the verifier StartSignIn gave you. A code is
// spent once; a wrong verifier fails with invalid_handoff_code.
func (s *AuthService) CompleteSignIn(ctx context.Context, code, codeVerifier string, opts ...AuthOption) (*Session, error) {
	if strings.TrimSpace(code) == "" {
		return nil, sdkError("code_required", "the code from the sign-in's return page is required")
	}
	if strings.TrimSpace(codeVerifier) == "" {
		return nil, sdkError("code_verifier_required", "the CodeVerifier StartSignIn returned is required")
	}
	return s.session(ctx, "/exchange", map[string]any{"code": code, "code_verifier": codeVerifier}, opts)
}

// RequestEmailVerification emails this user a six-digit code that proves they
// hold their address. Then call VerifyEmail with what they type.
func (u *UserScope) RequestEmailVerification(ctx context.Context, opts ...AuthOption) error {
	if u.accessToken == "" {
		return sdkError("access_token_required", "an end-user access token is required")
	}
	return u.c.Auth.post(ctx, "/verify-email/request", nil, staticToken(u.accessToken), opts)
}

// VerifyEmail confirms this user's address with the emailed code, and returns
// the user with EmailVerified set. A wrong or expired code fails with
// invalid_code; five wrong tries use a code up.
func (u *UserScope) VerifyEmail(ctx context.Context, code string, opts ...AuthOption) (*EndUser, error) {
	if u.accessToken == "" {
		return nil, sdkError("access_token_required", "an end-user access token is required")
	}
	var user EndUser
	if err := u.c.Auth.call(ctx, "/verify-email/confirm", map[string]any{"code": code}, staticToken(u.accessToken), opts, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

// DeleteAccount deletes this user's account. Their sessions everywhere end
// and they can no longer sign in; files they uploaded stay with the project,
// and rows that name them are kept. It cannot be undone.
//
// App stores require apps that offer sign-up to let users delete their
// account: call this from the handler behind your app's confirmation. Pass
// WithClientIP so the rate limit counts the user rather than your server.
func (u *UserScope) DeleteAccount(ctx context.Context, opts ...AuthOption) error {
	if u.accessToken == "" {
		return sdkError("access_token_required", "an end-user access token is required")
	}
	return u.c.Auth.do(ctx, http.MethodDelete, "/me", nil, staticToken(u.accessToken), opts, nil)
}

func (s *AuthService) session(ctx context.Context, path string, body any, opts []AuthOption) (*Session, error) {
	var out Session
	if err := s.call(ctx, path, body, nil, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *AuthService) post(ctx context.Context, path string, body any, token tokenSource, opts []AuthOption) error {
	return s.call(ctx, path, body, token, opts, nil)
}

// call POSTs to one of the project's end-user auth routes.
func (s *AuthService) call(ctx context.Context, path string, body any, token tokenSource, opts []AuthOption, v any) error {
	return s.do(ctx, http.MethodPost, path, body, token, opts, v)
}

// do sends a request to one of the project's end-user auth routes. It sends
// the publishable key, and the API key only to vouch for WithClientIP's
// address: the route is authorised by the publishable key either way.
func (s *AuthService) do(ctx context.Context, method, path string, body any, token tokenSource, opts []AuthOption, v any) error {
	projectID, err := s.c.requireProjectID("Auth")
	if err != nil {
		return err
	}
	publishableKey, err := s.c.requirePublishableKey("Auth")
	if err != nil {
		return err
	}
	var o authOptions
	for _, opt := range opts {
		opt(&o)
	}
	creds := credentials{publishableKey: publishableKey}
	if o.clientIP != "" {
		if s.c.apiKey == "" {
			return sdkError("api_key_required",
				"WithClientIP needs WithAPIKey on the client: only the project's secret key may vouch for a user's address")
		}
		creds.apiKey = s.c.apiKey
		creds.endUserIP = o.clientIP
	}
	var bearer string
	if token != nil {
		if bearer, err = token.token(ctx); err != nil {
			return err
		}
	}
	res, err := s.c.t.send(ctx, creds, bearer, request{
		method: method,
		path:   "/projects/" + segment(projectID) + "/auth" + path,
		body:   body,
	})
	if err != nil {
		return err
	}
	return res.decode(v)
}

// newCodeVerifier is a PKCE verifier (RFC 7636): 32 random bytes, 43
// characters of base64url.
func newCodeVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", &Error{Code: "random_unavailable", Message: "could not make a sign-in verifier: " + err.Error(), cause: err}
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
