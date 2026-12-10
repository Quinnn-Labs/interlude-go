package interlude

import (
	"context"
	"net/http"
	"testing"
)

func TestOrgsAsUserCarryTheUsersCredentials(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusCreated, map[string]any{"id": "o1", "name": "Acme", "role": "owner"}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithPublishableKey(testPublishableKey), WithBaseURL(api.URL))

	org, err := client.AsUser("user-token").Orgs().Create(context.Background(), "Acme", "")
	if err != nil || org.Role != "owner" {
		t.Fatalf("%+v %v", org, err)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/orgs" || req.Header.Get("Authorization") != "Bearer user-token" ||
		req.Header.Get("X-Publishable-Key") != testPublishableKey || req.Header.Get("X-API-Key") != "" {
		t.Fatalf("request %+v", req)
	}
	if body := jsonBody(t, req.Body); body["name"] != "Acme" || body["owner_id"] != nil {
		t.Fatalf("body %v", body)
	}
}

func TestOrgsAsTheProjectNameTheOwner(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusCreated, map[string]any{"id": "o1", "name": "Acme", "role": nil}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))
	if _, err := client.Orgs().Create(context.Background(), "Acme", "u9"); err != nil {
		t.Fatal(err)
	}
	req := api.last(t)
	if req.Header.Get("X-API-Key") != testAPIKey || jsonBody(t, req.Body)["owner_id"] != "u9" {
		t.Fatalf("request %+v", req)
	}
}

func TestSetAccessSendsTheOrgColumn(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) { answer(w, 200, map[string]any{}, nil) })
	client := NewClient(WithProjectID("proj_1"), WithAccessToken("acct"), WithBaseURL(api.URL))
	err := client.Table("docs").SetAccess(context.Background(), AccessRules{OrgColumn: "org_id", Select: AccessOrg, Insert: AccessOrg, Update: AccessOrgAdmin, Delete: AccessOrgAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if body := jsonBody(t, api.last(t).Body); body["org_column"] != "org_id" || body["update"] != "org_admin" {
		t.Fatalf("body %v", body)
	}
}

func TestListTablesAndColumns(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.URL.Path == "/projects/proj_1/tables" {
			answer(w, 200, []map[string]any{{"name": "orders", "row_estimate": 3}}, nil)
			return
		}
		answer(w, 200, []map[string]any{{"name": "id", "type": "uuid", "primary_key": true}}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))
	tables, err := client.ListTables(context.Background())
	if err != nil || len(tables) != 1 || tables[0].Name != "orders" || *tables[0].RowEstimate != 3 {
		t.Fatalf("%+v %v", tables, err)
	}
	cols, err := client.Table("orders").Columns(context.Background())
	if err != nil || !cols[0].PrimaryKey || api.last(t).Path != "/projects/proj_1/tables/orders/columns" {
		t.Fatalf("%+v %v", cols, err)
	}
}

func TestEmailsSend(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusAccepted, map[string]any{"to_user_id": "u1", "to": "a@x.test", "sent_at": "2026-12-10T00:00:00Z"}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))
	sent, err := client.Emails().Send(context.Background(), SendEmail{ToUserID: "u1", Subject: "Hi", Text: "Hello"})
	if err != nil || sent.To != "a@x.test" {
		t.Fatalf("%+v %v", sent, err)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/emails" || req.Header.Get("X-API-Key") != testAPIKey || jsonBody(t, req.Body)["to"] != nil {
		t.Fatalf("request %+v", req)
	}
}
