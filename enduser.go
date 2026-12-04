package interlude

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// EndUser is a user of your application, from one project's user pool.
// Distinct from Account: an end user exists only inside one project and has
// no access to Interlude itself.
type EndUser struct {
	ID            string     `json:"id"`
	ProjectID     string     `json:"project_id"`
	Email         *string    `json:"email"`
	DisplayName   *string    `json:"display_name"`
	AvatarURL     *string    `json:"avatar_url"`
	EmailVerified bool       `json:"email_verified"`
	LastSignInAt  *time.Time `json:"last_sign_in_at"`
	CreatedAt     time.Time  `json:"created_at"`
}

// AuthService is your app's users, as seen from your server.
type AuthService struct {
	c *Client
}

// GetUser returns the user an access token belongs to.
//
// This is how your server learns who sent a request: the app sends its
// user's token, and this asks Interlude whether the token is valid and whose
// it is. Pass the token, or the request's whole Authorization header;
// "Bearer " is stripped. An invalid or expired token fails with StatusCode 401.
//
//	user, err := client.Auth.GetUser(ctx, r.Header.Get("Authorization"))
func (s *AuthService) GetUser(ctx context.Context, accessToken string) (*EndUser, error) {
	accessToken = bareToken(accessToken)
	projectID, err := s.c.requireProjectID("Auth")
	if err != nil {
		return nil, err
	}
	publishableKey, err := s.c.requirePublishableKey("Auth")
	if err != nil {
		return nil, err
	}
	if accessToken == "" {
		return nil, sdkError("access_token_required", "an end-user access token is required")
	}
	res, err := s.c.t.send(ctx, credentials{publishableKey: publishableKey}, accessToken, request{
		method: http.MethodGet,
		path:   "/projects/" + segment(projectID) + "/auth/me",
	})
	if err != nil {
		return nil, err
	}
	var u EndUser
	if err := res.decode(&u); err != nil {
		return nil, err
	}
	return &u, nil
}

// UserScope is the data plane as one of your app's users. See Client.AsUser.
type UserScope struct {
	c           *Client
	accessToken string
}

// AsUser acts as one of your app's users, with the access token they sent
// your server (or the request's whole Authorization header).
//
// Requests carry their token and the publishable key, never the API key, so
// the table's access rules apply exactly as they would to that user's own
// app. Use this rather than the API key whenever a request is made on a
// user's behalf.
func (c *Client) AsUser(accessToken string) *UserScope {
	return &UserScope{c: c, accessToken: bareToken(accessToken)}
}

var bearerPrefix = regexp.MustCompile(`(?i)^\s*bearer(\s+|$)`)

// bareToken accepts a token or an Authorization header holding one.
func bareToken(credential string) string {
	return strings.TrimSpace(bearerPrefix.ReplaceAllString(credential, ""))
}

// Table returns a table's rows, as this user, within the table's access
// rules.
func (u *UserScope) Table(name string) *Table {
	projectID, err := u.c.requireProjectID("Table")
	if err == nil {
		_, err = u.c.requirePublishableKey("AsUser")
	}
	if err == nil && u.accessToken == "" {
		err = sdkError("access_token_required", "an end-user access token is required")
	}
	creds := credentials{
		publishableKey: u.c.publishableKey,
		// Not renewable: the token is the user's, and so is its refresh.
		tokens: staticToken(u.accessToken),
	}
	return &Table{
		t:      u.c.t,
		creds:  func() credentials { return creds },
		path:   rowsPath(projectID, name),
		tables: tablesPath(projectID),
		name:   name,
		err:    err,
	}
}

// GetUser returns who this user is. It fails with StatusCode 401 if the
// token is not valid.
func (u *UserScope) GetUser(ctx context.Context) (*EndUser, error) {
	return u.c.Auth.GetUser(ctx, u.accessToken)
}
