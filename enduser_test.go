package interlude

import (
	"context"
	"net/http"
	"testing"
)

func TestGetUserAsksTheProjectWhoTheTokenBelongsTo(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		answer(w, 200, map[string]any{
			"id": "eu_1", "project_id": "proj_1", "email": "ada@example.com", "display_name": nil,
			"avatar_url": nil, "email_verified": true, "last_sign_in_at": "2026-11-14T09:00:00Z",
			"disabled_at": nil, "created_at": "2026-11-01T09:00:00Z",
		}, nil)
	})

	user, err := serverClient(api, WithPublishableKey(testPublishableKey)).Auth.GetUser(context.Background(), "user.jwt.token")
	if err != nil {
		t.Fatal(err)
	}

	got := api.last(t)
	if got.Path != "/projects/proj_1/auth/me" {
		t.Errorf("path = %q", got.Path)
	}
	h := got.Header
	if h.Get("Authorization") != "Bearer user.jwt.token" || h.Get("X-Publishable-Key") != testPublishableKey || h.Get("X-API-Key") != "" {
		t.Errorf("headers = %v", h)
	}
	if user.ID != "eu_1" || *user.Email != "ada@example.com" || !user.EmailVerified || user.DisplayName != nil {
		t.Errorf("user = %+v", user)
	}
}

func TestAnInvalidEndUserTokenIsA401(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { refuse(w, 401, "invalid_token", nil) })

	_, err := serverClient(api, WithPublishableKey(testPublishableKey)).AsUser("expired").GetUser(context.Background())

	if e := asInterludeError(t, err); e.StatusCode != 401 || e.Code != "invalid_token" {
		t.Errorf("error = %+v", e)
	}
}

func TestGetUserNeedsThePublishableKey(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, nil, nil) })

	_, err := serverClient(api).Auth.GetUser(context.Background(), "t")

	if e := asInterludeError(t, err); e.Code != "publishable_key_required" {
		t.Errorf("code = %q", e.Code)
	}
	if len(api.all()) != 0 {
		t.Error("a request was sent")
	}
}

func TestGetUserTakesTheAuthorizationHeaderAsItArrives(t *testing.T) {
	for _, header := range []string{"Bearer user.jwt.token", "bearer   user.jwt.token ", "user.jwt.token"} {
		api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			answer(w, 200, map[string]any{"id": "eu_1", "project_id": "proj_1", "created_at": "2026-11-01T09:00:00Z"}, nil)
		})
		if _, err := serverClient(api, WithPublishableKey(testPublishableKey)).Auth.GetUser(context.Background(), header); err != nil {
			t.Fatalf("%q: %v", header, err)
		}
		if got := api.last(t).Header.Get("Authorization"); got != "Bearer user.jwt.token" {
			t.Errorf("%q: Authorization = %q", header, got)
		}
	}
}

func TestGetUserWithoutATokenIsRefusedBeforeSending(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, nil, nil) })
	for _, missing := range []string{"", "Bearer ", "  "} {
		_, err := serverClient(api, WithPublishableKey(testPublishableKey)).Auth.GetUser(context.Background(), missing)
		if e := asInterludeError(t, err); e.Code != "access_token_required" {
			t.Errorf("%q: code = %q", missing, e.Code)
		}
	}
	if len(api.all()) != 0 {
		t.Error("a request was sent")
	}
}
