// Package interlude is the official Go SDK for the Interlude BaaS platform,
// for servers, scripts and CLIs.
//
// # Credentials
//
// Interlude has several credentials, and each reaches different routes. Pass
// the ones your code needs:
//
//   - WithAPIKey (il_sk_...): the secret project key. Your server acting as
//     the project: Client.Table and Client.Storage. Keep it out of anything
//     that ships to a browser or phone.
//   - WithPublishableKey (il_pk_...): names the project and authorises
//     nothing on its own. Needed to act as one of your app's users
//     (Client.AsUser) and to check their tokens (Client.Auth).
//   - WithAccessToken: an Interlude account JWT, for managing projects and
//     API keys. Or call Client.Account.SignIn instead, which also keeps the
//     token fresh.
//   - WithProjectID: which project tables, storage and end-user auth act on.
//     Not a secret.
//
// Missing configuration is reported when a feature is used, not by
// NewClient, so a client built for one job does not need the credentials of
// another.
//
//	client := interlude.NewClient(
//		interlude.WithProjectID("proj_123"),
//		interlude.WithAPIKey(os.Getenv("INTERLUDE_API_KEY")),
//	)
//	row, err := client.Table("todos").Insert(ctx, interlude.Row{"title": "Ship it"})
//
// # Errors
//
// Every error the SDK returns for a failed call is an *Error (use errors.As),
// whether the API refused the request or the SDK refused to send it. A
// cancelled or expired context is still detectable with errors.Is.
//
// A Client is safe for concurrent use.
package interlude

import (
	"net/http"
	"strings"
	"time"
)

// DefaultBaseURL is the default base URL for the Interlude API.
const DefaultBaseURL = "https://api.useinterlude.com"

// Key prefixes, used only to recognise a credential passed in the wrong
// place and say so. Only the server can tell whether a key is valid.
const (
	apiKeyPrefix         = "il_sk_"
	publishableKeyPrefix = "il_pk_"
)

// Client is the Interlude API client.
type Client struct {
	t              *transport
	apiKey         string
	publishableKey string
	projectID      string
	// configErr is a credential passed in the wrong place. Every call returns
	// it, so the mistake is reported where the caller is already checking
	// errors rather than as an opaque 401 from the server.
	configErr error

	// Account signs in to an Interlude account and keeps its token fresh.
	Account *AccountService
	// Projects manages the account's projects. Needs an account credential.
	Projects *ProjectsService
	// APIKeys manages a project's API keys. Needs an account credential.
	APIKeys *APIKeysService
	// Storage is the project's files. Needs the API key or an account
	// credential.
	Storage *StorageService
	// Auth checks your app's users' access tokens.
	Auth *AuthService
}

// Option configures a Client.
type Option func(*options)

type options struct {
	baseURL        string
	httpClient     *http.Client
	accessToken    string
	apiKey         string
	publishableKey string
	projectID      string
}

// WithAccessToken sets an Interlude account access token (a JWT), used for
// projects and API keys. It is used as is and never renewed; see
// AccountService.SignIn for a session that renews itself.
func WithAccessToken(token string) Option { return func(o *options) { o.accessToken = token } }

// WithAPIKey sets the secret project API key (il_sk_...). Server-side only.
func WithAPIKey(key string) Option { return func(o *options) { o.apiKey = key } }

// WithPublishableKey sets the project's publishable key (il_pk_...).
func WithPublishableKey(key string) Option { return func(o *options) { o.publishableKey = key } }

// WithProjectID sets the project that tables, storage and end-user auth act
// on.
func WithProjectID(id string) Option { return func(o *options) { o.projectID = id } }

// WithBaseURL overrides the API base URL, for local development.
func WithBaseURL(baseURL string) Option { return func(o *options) { o.baseURL = baseURL } }

// WithHTTPClient sets the HTTP client used for requests, including uploads
// to object storage.
func WithHTTPClient(c *http.Client) Option { return func(o *options) { o.httpClient = c } }

// NewClient creates a Client.
func NewClient(opts ...Option) *Client {
	o := options{
		baseURL:    DefaultBaseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
	for _, opt := range opts {
		opt(&o)
	}

	c := &Client{
		t:              &transport{baseURL: strings.TrimRight(o.baseURL, "/"), http: o.httpClient},
		apiKey:         o.apiKey,
		publishableKey: o.publishableKey,
		projectID:      o.projectID,
		configErr:      checkCredentialTypes(o),
	}
	c.Account = &AccountService{t: c.t, static: o.accessToken}
	c.Projects = &ProjectsService{c: c}
	c.APIKeys = &APIKeysService{c: c}
	c.Storage = &StorageService{c: c}
	c.Auth = &AuthService{c: c}
	return c
}

// serverCredentials is who a server-side data request is, in order: the API
// key, then the account, then the publishable key alone (anonymous).
//
// The publishable key is never sent with the API key or an account token.
// The API reads a publishable key with no end-user token as an anonymous
// caller, so sending it alongside would quietly drop a server to anonymous.
func (c *Client) serverCredentials() credentials {
	if c.apiKey != "" {
		return credentials{apiKey: c.apiKey}
	}
	if c.Account.SignedIn() {
		return credentials{tokens: c.Account}
	}
	return credentials{publishableKey: c.publishableKey}
}

// accountCredentials is the account credential, or an explanation of why
// there is none.
func (c *Client) accountCredentials() (credentials, error) {
	if c.configErr != nil {
		return credentials{}, c.configErr
	}
	if !c.Account.SignedIn() {
		return credentials{}, sdkError("access_token_required",
			"this call needs an Interlude account: pass WithAccessToken, or call client.Account.SignIn first")
	}
	return credentials{tokens: c.Account}, nil
}

func (c *Client) requireProjectID(feature string) (string, error) {
	if c.configErr != nil {
		return "", c.configErr
	}
	if c.projectID == "" {
		return "", sdkError("project_id_required", "WithProjectID is required to use "+feature)
	}
	return c.projectID, nil
}

func (c *Client) requirePublishableKey(feature string) (string, error) {
	if c.publishableKey == "" {
		return "", sdkError("publishable_key_required",
			"WithPublishableKey is required to use "+feature+"; find it on your project's API keys page")
	}
	return c.publishableKey, nil
}

// checkCredentialTypes refuses a key passed where a different credential
// belongs. Each mistake fails later as an opaque 401, or worse, works with
// the wrong authority.
func checkCredentialTypes(o options) error {
	switch {
	case strings.HasPrefix(o.accessToken, apiKeyPrefix):
		return sdkError("wrong_credential",
			"a project API key was passed to WithAccessToken; use WithAPIKey instead. WithAccessToken takes an Interlude account token, for managing projects and API keys")
	case strings.HasPrefix(o.accessToken, publishableKeyPrefix):
		return sdkError("wrong_credential",
			"a publishable key was passed to WithAccessToken; use WithPublishableKey instead")
	case strings.HasPrefix(o.apiKey, publishableKeyPrefix):
		return sdkError("wrong_credential",
			"a publishable key was passed to WithAPIKey; use WithPublishableKey instead. WithAPIKey takes the secret key (il_sk_...)")
	case strings.HasPrefix(o.publishableKey, apiKeyPrefix):
		return sdkError("wrong_credential",
			"the secret API key was passed to WithPublishableKey; use WithAPIKey instead, and keep it on your server")
	}
	return nil
}
