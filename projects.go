package interlude

import (
	"context"
	"net/http"
	"time"
)

// Project represents an Interlude project.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Region    string    `json:"region"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateProjectRequest is the payload for creating a project.
type CreateProjectRequest struct {
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Region string `json:"region"`
}

// ProjectsService manages the account's projects. Every call needs an
// account credential.
type ProjectsService struct {
	c *Client
}

func (s *ProjectsService) do(ctx context.Context, r request, v any) error {
	creds, err := s.c.accountCredentials()
	if err != nil {
		return err
	}
	return s.c.t.do(ctx, creds, r, v)
}

// Create creates a new project.
func (s *ProjectsService) Create(ctx context.Context, req *CreateProjectRequest) (*Project, error) {
	var p Project
	if err := s.do(ctx, request{method: http.MethodPost, path: "/projects", body: req}, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// List returns all projects for the signed-in account.
func (s *ProjectsService) List(ctx context.Context) ([]Project, error) {
	var ps []Project
	if err := s.do(ctx, request{method: http.MethodGet, path: "/projects"}, &ps); err != nil {
		return nil, err
	}
	return ps, nil
}

// Get retrieves a single project by ID.
func (s *ProjectsService) Get(ctx context.Context, id string) (*Project, error) {
	var p Project
	if err := s.do(ctx, request{method: http.MethodGet, path: "/projects/" + segment(id)}, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Delete removes a project by ID.
func (s *ProjectsService) Delete(ctx context.Context, id string) error {
	return s.do(ctx, request{method: http.MethodDelete, path: "/projects/" + segment(id)}, nil)
}
