package interlude

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Projects and API keys are control-plane routes, which the API gates to
// account principals: the account access token travels as
// "Authorization: Bearer <jwt>", and X-API-Key is never set.
func TestControlPlaneRequestSendsBearerAccessToken(t *testing.T) {
	const token = "header.payload.signature"
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		answer(w, 200, []map[string]any{{"id": "proj_1", "name": "My App", "slug": "my-app"}}, nil)
	})

	client := NewClient(WithAccessToken(token), WithAPIKey("il_sk_v1_s"), WithBaseURL(api.URL))
	projects, err := client.Projects.List(context.Background())
	if err != nil {
		t.Fatalf("Projects.List: %v", err)
	}

	got := api.last(t)
	if got.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("Authorization = %q", got.Header.Get("Authorization"))
	}
	if got.Header.Get("X-API-Key") != "" {
		t.Errorf("X-API-Key must not be sent to the control plane, got %q", got.Header.Get("X-API-Key"))
	}
	if len(projects) != 1 || projects[0].ID != "proj_1" {
		t.Errorf("projects = %+v", projects)
	}
}

func TestAccountCallWithoutAccountCredentialIsRefusedBeforeSending(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, nil, nil) })

	_, err := NewClient(WithAPIKey("il_sk_v1_s"), WithBaseURL(api.URL)).Projects.List(context.Background())

	e := asInterludeError(t, err)
	if e.Code != "access_token_required" || e.StatusCode != 0 {
		t.Errorf("error = %+v", e)
	}
	if n := len(api.all()); n != 0 {
		t.Errorf("%d requests sent, want 0", n)
	}
}

func TestCredentialsInTheWrongPlaceAreRefused(t *testing.T) {
	cases := []struct {
		opt  Option
		want string
	}{
		{WithAccessToken("il_sk_v1_abc"), "project API key was passed to WithAccessToken"},
		{WithAccessToken("il_pk_v1_abc"), "publishable key was passed to WithAccessToken"},
		{WithAPIKey("il_pk_v1_abc"), "publishable key was passed to WithAPIKey"},
		{WithPublishableKey("il_sk_v1_abc"), "secret API key was passed to WithPublishableKey"},
	}
	for _, tc := range cases {
		client := NewClient(tc.opt, WithProjectID("proj_1"), WithBaseURL("http://127.0.0.1:1"))
		_, errProjects := client.Projects.List(context.Background())
		_, errRows := client.Table("todos").List(context.Background(), nil)
		for _, err := range []error{errProjects, errRows} {
			e := asInterludeError(t, err)
			if e.Code != "wrong_credential" || !strings.Contains(e.Message, tc.want) {
				t.Errorf("error = %+v, want message containing %q", e, tc.want)
			}
		}
	}
}

func TestAPIErrorEnvelopeIsSurfaced(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		refuse(w, 403, "insufficient_permissions", nil)
	})

	_, err := NewClient(WithAccessToken("t"), WithBaseURL(api.URL)).Projects.List(context.Background())

	e := asInterludeError(t, err)
	if e.StatusCode != 403 || e.Code != "insufficient_permissions" {
		t.Errorf("error = %+v", e)
	}
}

func TestNonJSONErrorResponseIsStillAnError(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte("<html>Bad Gateway</html>"))
	})

	_, err := NewClient(WithAccessToken("t"), WithBaseURL(api.URL)).Projects.List(context.Background())

	e := asInterludeError(t, err)
	if e.StatusCode != 502 || e.Code != "unknown_error" {
		t.Errorf("error = %+v", e)
	}
}

func TestIDsAreEncodedIntoTheirPathSegment(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, map[string]any{}, nil) })

	_, _ = NewClient(WithAccessToken("t"), WithBaseURL(api.URL+"/")).APIKeys.Get(context.Background(), "proj_1", "../../projects")

	if got := api.last(t).RawPath; got != "/projects/proj_1/api-keys/..%2F..%2Fprojects" {
		t.Errorf("path = %q", got)
	}
}
