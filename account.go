package interlude

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// RefreshSkew is how long before its real expiry an account access token is
// renewed, so a slow request never races the token dying mid-flight.
const RefreshSkew = 60 * time.Second

// AccountService signs in to an Interlude account, and keeps its token fresh.
//
// For scripts, CLIs and provisioning jobs that manage projects and API keys.
// Not for your application's users; that is Client.AsUser.
//
// A client starts with the WithAccessToken token, if any. That token is used
// as is and never renewed. After SignIn the client holds a session instead:
// the access token is renewed shortly before it expires, and once more if the
// API refuses it. The session lives in memory only.
//
// Safe for concurrent use. Callers that find the token expiring wait for one
// refresh rather than each starting their own: the server rotates refresh
// tokens on use, so two overlapping refreshes would revoke each other's.
type AccountService struct {
	t      *transport
	static string

	mu           sync.Mutex
	accessToken  string
	refreshToken string
	// expiresAt carries Go's monotonic clock reading, so a wall clock that
	// jumps cannot make a fresh token look expired or the reverse.
	expiresAt time.Time
}

// Account is an Interlude account: the person who owns projects.
type Account struct {
	AccountID   string `json:"account_id"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

type tokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

// SignIn signs in with email and password, and returns the account.
func (s *AccountService) SignIn(ctx context.Context, email, password string) (*Account, error) {
	var pair tokenPair
	err := s.t.do(ctx, credentials{}, request{
		method: http.MethodPost,
		path:   "/auth/login",
		body:   map[string]string{"email": email, "password": password},
	}, &pair)
	if err != nil {
		return nil, err
	}
	s.adopt(pair)
	return s.Me(ctx)
}

// SignUpInput is the payload for SignUp.
type SignUpInput struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
}

// SignUp creates an account, signs in to it, and returns it.
func (s *AccountService) SignUp(ctx context.Context, in SignUpInput) (*Account, error) {
	var pair tokenPair
	if err := s.t.do(ctx, credentials{}, request{method: http.MethodPost, path: "/auth/register", body: in}, &pair); err != nil {
		return nil, err
	}
	s.adopt(pair)
	return s.Me(ctx)
}

// SignOut ends the session here and on the server.
//
// The server call is best effort: the local session is gone whether or not
// it succeeds, and its error is not returned. A client built with
// WithAccessToken falls back to that token afterwards.
func (s *AccountService) SignOut(ctx context.Context) {
	s.mu.Lock()
	refreshToken := s.refreshToken
	s.clearLocked()
	s.mu.Unlock()

	if refreshToken != "" {
		_, _ = s.t.send(ctx, credentials{}, "", request{
			method: http.MethodPost,
			path:   "/auth/logout",
			body:   map[string]string{"refresh_token": refreshToken},
		})
	}
}

// Me returns the account the current token belongs to.
func (s *AccountService) Me(ctx context.Context) (*Account, error) {
	if !s.SignedIn() {
		return nil, sdkError("access_token_required", "not signed in: pass WithAccessToken, or call SignIn first")
	}
	var me Account
	if err := s.t.do(ctx, credentials{tokens: s}, request{method: http.MethodGet, path: "/auth/me"}, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

// SignedIn reports whether the client holds an account credential of either
// kind.
func (s *AccountService) SignedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshToken != "" || s.static != ""
}

// token implements tokenSource.
func (s *AccountService) token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshToken == "" {
		return s.static, nil
	}
	if time.Until(s.expiresAt) > RefreshSkew {
		return s.accessToken, nil
	}
	if err := s.refreshLocked(ctx); err != nil {
		return "", err
	}
	return s.accessToken, nil
}

// renew implements tokenSource. Another goroutine may already have renewed
// the token; refreshing again would rotate a perfectly good new pair.
func (s *AccountService) renew(ctx context.Context, rejected string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshToken == "" {
		return "", nil
	}
	if s.accessToken == rejected {
		if err := s.refreshLocked(ctx); err != nil {
			return "", err
		}
	}
	return s.accessToken, nil
}

// refreshLocked exchanges the refresh token for a new pair. The caller holds
// s.mu.
//
// Only a refresh token the server actually refused ends the session. A
// network failure or a 5xx says nothing about the token, so it is returned
// and the session stands for the next attempt.
func (s *AccountService) refreshLocked(ctx context.Context) error {
	res, err := s.t.send(ctx, credentials{}, "", request{
		method: http.MethodPost,
		path:   "/auth/refresh",
		body:   map[string]string{"refresh_token": s.refreshToken},
	})
	if err != nil {
		var apiErr *Error
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
			s.clearLocked()
		}
		return err
	}
	var pair tokenPair
	if err := res.decode(&pair); err != nil {
		return err
	}
	s.adoptLocked(pair)
	return nil
}

func (s *AccountService) adopt(pair tokenPair) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adoptLocked(pair)
}

func (s *AccountService) adoptLocked(pair tokenPair) {
	s.accessToken = pair.AccessToken
	s.refreshToken = pair.RefreshToken
	s.expiresAt = time.Now().Add(time.Duration(pair.ExpiresIn) * time.Second)
}

func (s *AccountService) clearLocked() {
	s.accessToken = ""
	s.refreshToken = ""
	s.expiresAt = time.Time{}
}
