package interlude

import (
	"context"
	"net/http"
	"time"
)

// APIKeyMetadata is the safe representation of an API key (no raw key).
type APIKeyMetadata struct {
	ID         string     `json:"id"`
	DisplayID  string     `json:"display_id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// CreateAPIKeyRequest is the payload for creating an API key.
type CreateAPIKeyRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// CreateAPIKeyResponse is the response for a successful key creation. Key is
// the raw key, returned only this once.
type CreateAPIKeyResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
}

// RotateAPIKeyResponse is the response for a successful key rotation. Key is
// the new raw key, returned only this once.
type RotateAPIKeyResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
}

// APIKeysService manages a project's API keys. Every call needs an account
// credential.
type APIKeysService struct {
	c *Client
}

func (s *APIKeysService) do(ctx context.Context, r request, v any) error {
	creds, err := s.c.accountCredentials()
	if err != nil {
		return err
	}
	return s.c.t.do(ctx, creds, r, v)
}

func keysPath(projectID string) string {
	return "/projects/" + segment(projectID) + "/api-keys"
}

func keyPath(projectID, keyID string) string {
	return keysPath(projectID) + "/" + segment(keyID)
}

// Create creates a new API key for the given project.
func (s *APIKeysService) Create(ctx context.Context, projectID string, req *CreateAPIKeyRequest) (*CreateAPIKeyResponse, error) {
	var resp CreateAPIKeyResponse
	if err := s.do(ctx, request{method: http.MethodPost, path: keysPath(projectID), body: req}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// List returns all API keys for the given project.
func (s *APIKeysService) List(ctx context.Context, projectID string) ([]APIKeyMetadata, error) {
	var keys []APIKeyMetadata
	if err := s.do(ctx, request{method: http.MethodGet, path: keysPath(projectID)}, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// Get retrieves a single API key by ID within the given project.
func (s *APIKeysService) Get(ctx context.Context, projectID, keyID string) (*APIKeyMetadata, error) {
	var key APIKeyMetadata
	if err := s.do(ctx, request{method: http.MethodGet, path: keyPath(projectID, keyID)}, &key); err != nil {
		return nil, err
	}
	return &key, nil
}

// Revoke revokes an API key by ID within the given project.
func (s *APIKeysService) Revoke(ctx context.Context, projectID, keyID string) error {
	return s.do(ctx, request{method: http.MethodDelete, path: keyPath(projectID, keyID)}, nil)
}

// Rotate rotates an API key, generating a new raw key value.
func (s *APIKeysService) Rotate(ctx context.Context, projectID, keyID string) (*RotateAPIKeyResponse, error) {
	var resp RotateAPIKeyResponse
	if err := s.do(ctx, request{method: http.MethodPost, path: keyPath(projectID, keyID) + "/rotate"}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
