package interlude

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

const (
	testAPIKey         = "il_sk_v1_secret"
	testPublishableKey = "il_pk_v1_public"
	rowsURL            = "/projects/proj_1/tables/todos/rows"
)

func serverClient(api *fakeAPI, opts ...Option) *Client {
	return NewClient(append([]Option{WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL)}, opts...)...)
}

func TestInsertSendsTheAPIKeyAndTheRow(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		answer(w, 201, map[string]any{"id": "r1", "title": "Ship", "points": 9007199254740993}, nil)
	})

	row, err := serverClient(api).Table("todos").Insert(context.Background(), Row{"title": "Ship"})
	if err != nil {
		t.Fatal(err)
	}

	got := api.last(t)
	if got.Method != "POST" || got.Path != rowsURL {
		t.Errorf("%s %s", got.Method, got.Path)
	}
	if got.Header.Get("X-API-Key") != testAPIKey || got.Header.Get("Authorization") != "" {
		t.Errorf("headers = %v", got.Header)
	}
	if b := jsonBody(t, got.Body); b["title"] != "Ship" {
		t.Errorf("body = %v", b)
	}
	// A bigint beyond float64's exact range survives.
	if n, _ := row["points"].(json.Number); n.String() != "9007199254740993" {
		t.Errorf("points = %#v", row["points"])
	}
}

func TestTheAPIKeyIsNeverSentWithThePublishableKey(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })

	_, _ = serverClient(api, WithPublishableKey(testPublishableKey)).Table("todos").List(context.Background(), nil)

	if h := api.last(t).Header; h.Get("X-Publishable-Key") != "" || h.Get("X-API-Key") != testAPIKey {
		t.Errorf("headers = %v", h)
	}
}

func TestPageSendsOptionsAndReadsHasMore(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		answer(w, 200, []any{map[string]any{"id": "r1"}}, map[string]any{"has_more": true})
	})

	page, err := serverClient(api).Table("todos").Page(context.Background(), &ListOptions{
		Limit: 10, Offset: 20, OrderBy: "created_at", Order: "DESC",
		Filters: []Filter{{"done", OpEq, false}, {"title", OpContains, "ship"}, {"score", OpGt, 1e21}},
	})
	if err != nil {
		t.Fatal(err)
	}

	q := api.last(t).Query
	want := url.Values{
		"limit": {"10"}, "offset": {"20"}, "order_by": {"created_at"}, "order": {"DESC"},
		"filter": {"done.eq.false", "title.contains.ship", "score.gt.1000000000000000000000"},
	}
	if !reflect.DeepEqual(q, want) {
		t.Errorf("query = %v\nwant    %v", q, want)
	}
	if !page.HasMore || len(page.Rows) != 1 {
		t.Errorf("page = %+v", page)
	}
}

func TestEmptyListIsAnEmptySliceAndNoMore(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })

	page, err := serverClient(api).Table("todos").Page(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.Rows == nil || len(page.Rows) != 0 || page.HasMore {
		t.Errorf("page = %#v", page)
	}
}

func TestTableNamesAndIDsStayInsideTheirSegment(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, map[string]any{}, nil) })

	_, _ = serverClient(api).Table("a/b").Get(context.Background(), "../../api-keys")

	if got := api.last(t).RawPath; got != "/projects/proj_1/tables/a%2Fb/rows/..%2F..%2Fapi-keys" {
		t.Errorf("path = %q", got)
	}
}

func TestUpdateDeleteAndSummarize(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch {
		case r.Method == "DELETE":
			w.WriteHeader(204)
		case r.URL.Path == rowsURL+"/summary":
			answer(w, 200, map[string]any{"groups": []any{map[string]any{"key": "eu", "value": 3}}, "truncated": true}, nil)
		default:
			answer(w, 200, map[string]any{"id": "r1", "done": true}, nil)
		}
	})
	table := serverClient(api).Table("todos")
	ctx := context.Background()

	if row, err := table.Update(ctx, "r1", Row{"done": true}); err != nil || row["done"] != true {
		t.Errorf("Update = %v, %v", row, err)
	}
	if got := api.last(t); got.Method != "PATCH" || got.Path != rowsURL+"/r1" {
		t.Errorf("%s %s", got.Method, got.Path)
	}
	if err := table.Delete(ctx, "r1"); err != nil {
		t.Errorf("Delete: %v", err)
	}

	s, err := table.Summarize(ctx, &SummarizeOptions{Measure: MeasureSum, Column: "points", GroupBy: "region"})
	if err != nil {
		t.Fatal(err)
	}
	if q := api.last(t).Query; q.Get("measure") != "sum" || q.Get("column") != "points" || q.Get("group_by") != "region" {
		t.Errorf("query = %v", q)
	}
	if !s.Truncated || s.Groups[0].Key != "eu" || s.Groups[0].Value.(json.Number).String() != "3" {
		t.Errorf("summary = %+v", s)
	}
}

func TestMatchingWritesSendExpectedAndKeepMismatchDetails(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method == "PATCH" {
			answer(w, 200, map[string]any{"affected": 2}, nil)
			return
		}
		refuse(w, 409, "row_count_mismatch", map[string]any{"expected": 2, "actual": 5})
	})
	table := serverClient(api).Table("todos")
	opts := MatchingOptions{Filters: []Filter{{"list", OpEq, "inbox"}}, Expected: 2}

	n, err := table.UpdateMatching(context.Background(), Row{"done": true}, opts)
	if err != nil || n != 2 {
		t.Fatalf("UpdateMatching = %d, %v", n, err)
	}
	if q := api.last(t).Query; q.Get("expected") != "2" || q.Get("filter") != "list.eq.inbox" {
		t.Errorf("query = %v", q)
	}

	_, err = table.DeleteMatching(context.Background(), opts)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v", err)
	}
	if expected, actual, ok := e.RowCountMismatch(); !ok || expected != 2 || actual != 5 {
		t.Errorf("RowCountMismatch = %d, %d, %v", expected, actual, ok)
	}
}

func TestTableWithoutProjectIDIsRefused(t *testing.T) {
	_, err := NewClient(WithAPIKey(testAPIKey)).Table("todos").List(context.Background(), nil)
	if e := asInterludeError(t, err); e.Code != "project_id_required" {
		t.Errorf("code = %q", e.Code)
	}
}

func TestWithOnlyAPublishableKeyTheRequestIsAnonymous(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })

	_, _ = NewClient(WithProjectID("proj_1"), WithPublishableKey(testPublishableKey), WithBaseURL(api.URL)).
		Table("todos").List(context.Background(), nil)

	if h := api.last(t).Header; h.Get("X-Publishable-Key") != testPublishableKey || h.Get("Authorization") != "" {
		t.Errorf("headers = %v", h)
	}
}

func TestAsUserSendsTheUsersTokenAndPublishableKeyNeverTheAPIKey(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })

	_, err := serverClient(api, WithPublishableKey(testPublishableKey)).
		AsUser("user.jwt.token").Table("todos").List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	h := api.last(t).Header
	if h.Get("Authorization") != "Bearer user.jwt.token" || h.Get("X-Publishable-Key") != testPublishableKey || h.Get("X-API-Key") != "" {
		t.Errorf("headers = %v", h)
	}
}

func TestAsUserNeedsThePublishableKey(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })

	_, err := serverClient(api).AsUser("user.jwt.token").Table("todos").List(context.Background(), nil)

	if e := asInterludeError(t, err); e.Code != "publishable_key_required" {
		t.Errorf("code = %q", e.Code)
	}
	if len(api.all()) != 0 {
		t.Error("a request was sent")
	}
}

func TestCancelledContextIsANetworkErrorThatStillUnwraps(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) { answer(w, 200, []any{}, nil) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := serverClient(api).Table("todos").List(ctx, nil)

	if e := asInterludeError(t, err); e.Code != "network_error" {
		t.Errorf("code = %q", e.Code)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
	}
}
