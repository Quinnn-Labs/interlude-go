package interlude

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

const columnsPath = "/projects/proj_1/tables/events/columns"

func TestCreateMakesTheTableThenEachColumn(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 201, map[string]any{}, nil) })

	added, err := serverClient(api).Table("events").Create(context.Background(), []Column{
		{Name: "title", Type: "text", NotNull: true},
		{Name: "capacity", Type: "integer", Default: 0},
		{Name: "open", Type: "boolean", Default: true},
		{Name: "slug", Type: "text", Unique: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"title", "capacity", "open", "slug"}; !reflect.DeepEqual(added, want) {
		t.Errorf("added = %v", added)
	}

	reqs := api.all()
	wantPaths := []string{"/projects/proj_1/tables", columnsPath, columnsPath, columnsPath, columnsPath}
	wantBodies := []map[string]any{
		{"name": "events"},
		{"name": "title", "type": "text", "nullable": false},
		{"name": "capacity", "type": "integer", "default": "0"},
		{"name": "open", "type": "boolean", "default": "true"},
		{"name": "slug", "type": "text", "unique": true},
	}
	if len(reqs) != len(wantPaths) {
		t.Fatalf("%d requests", len(reqs))
	}
	for i, r := range reqs {
		var body map[string]any
		_ = json.Unmarshal(r.Body, &body)
		if r.Path != wantPaths[i] || !reflect.DeepEqual(body, wantBodies[i]) || r.Header.Get("X-API-Key") != testAPIKey {
			t.Errorf("request %d = %s %s %v", i, r.Method, r.Path, body)
		}
	}
}

func TestCreateLeavesWhatExistsAlone(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		switch {
		case r.URL.Path == "/projects/proj_1/tables":
			refuse(w, 409, "table_already_exists", nil)
		case b["name"] == "title":
			refuse(w, 409, "column_already_exists", nil)
		default:
			answer(w, 201, map[string]any{}, nil)
		}
	})

	added, err := serverClient(api).Table("events").Create(context.Background(), []Column{{Name: "title", Type: "text"}, {Name: "venue", Type: "text"}})
	if err != nil || !reflect.DeepEqual(added, []string{"venue"}) {
		t.Errorf("added = %v, err = %v", added, err)
	}
}

func TestCreateSurfacesAnyOtherFailure(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.URL.Path == columnsPath {
			refuse(w, 400, "column_type_unsupported", nil)
			return
		}
		answer(w, 201, map[string]any{}, nil)
	})

	_, err := serverClient(api).Table("events").Create(context.Background(), []Column{{Name: "bad", Type: "nope"}})
	if e := asInterludeError(t, err); e.Code != "column_type_unsupported" {
		t.Errorf("code = %q", e.Code)
	}
}

func TestSetAccessPutsAllFourRules(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, map[string]any{}, nil) })

	err := serverClient(api).Table("todos").SetAccess(context.Background(), AccessRules{
		OwnerColumn: "owner_id", Select: AccessOwner, Insert: AccessOwner, Update: AccessOwner, Delete: AccessNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := api.last(t)
	var body map[string]any
	_ = json.Unmarshal(r.Body, &body)
	want := map[string]any{"owner_column": "owner_id", "manager_column": "", "org_column": "", "select": "owner", "insert": "owner", "update": "owner", "delete": "none"}
	if r.Method != http.MethodPut || r.Path != "/projects/proj_1/tables/todos/access" || !reflect.DeepEqual(body, want) {
		t.Errorf("request = %s %s %v", r.Method, r.Path, body)
	}
}

func TestSetAccessSendsTheManagerColumn(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, map[string]any{}, nil) })

	err := serverClient(api).Table("claims").SetAccess(context.Background(), AccessRules{
		OwnerColumn: "claimer_id", ManagerColumn: "list_owner",
		Select: AccessOwnerOrManager, Insert: AccessOwner, Update: AccessNone, Delete: AccessOwnerOrManager,
	})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(api.last(t).Body, &body)
	want := map[string]any{"owner_column": "claimer_id", "manager_column": "list_owner", "org_column": "",
		"select": "owner_or_manager", "insert": "owner", "update": "none", "delete": "owner_or_manager"}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v", body)
	}
}
