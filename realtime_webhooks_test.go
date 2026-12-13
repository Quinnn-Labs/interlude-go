package interlude

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestListenDeliversChangesAndStopsOnContext(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "retry: 3000\n\nevent: ready\ndata: {}\n\n: ping\n\n")
		fmt.Fprint(w, "event: insert\ndata: {\"type\":\"insert\",\"table\":\"orders\",\"record\":{\"id\":\"r1\"},\"old_record\":null}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got []RowChange
	err := client.Table("orders").Listen(ctx, []string{"INSERT"}, func(c RowChange) {
		got = append(got, c)
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if len(got) != 1 || got[0].Type != "insert" || got[0].Record["id"] != "r1" {
		t.Fatalf("got %+v", got)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/tables/orders/changes" || req.Query.Get("events") != "insert" || req.Header.Get("X-API-Key") != testAPIKey {
		t.Fatalf("request %+v", req)
	}
}

func TestListenReturnsAFatalError(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		refuse(w, http.StatusConflict, "realtime_not_enabled", nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))
	err := client.Table("orders").Listen(context.Background(), nil, func(RowChange) {})
	var e *Error
	if !errors.As(err, &e) || e.Code != "realtime_not_enabled" {
		t.Fatalf("err %v", err)
	}
}

func sign(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10) + "."))
	mac.Write(body)
	return "t=" + strconv.FormatInt(ts, 10) + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyWebhook(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"id": "7", "type": "insert", "table": "orders", "record": map[string]any{"id": "r1"}})
	now := time.Now().Unix()

	p, err := VerifyWebhook(body, sign("whsec_s", now, body), "whsec_s", 0)
	if err != nil || p.Type != "insert" || p.Record["id"] != "r1" {
		t.Fatalf("genuine: %+v, %v", p, err)
	}
	for name, sig := range map[string]string{
		"wrong secret": sign("whsec_other", now, body),
		"tampered":     sign("whsec_s", now, []byte(`{"id":"8"}`)),
		"old":          sign("whsec_s", now-3600, body),
		"missing":      "",
	} {
		var e *Error
		if _, err := VerifyWebhook(body, sig, "whsec_s", 0); !errors.As(err, &e) || e.Code != "invalid_signature" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWebhooksUseTheAccountSession(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusCreated, map[string]any{"id": "w1", "table": "orders", "events": []string{"insert"}, "url": "https://x.test/h", "enabled": true, "secret": "whsec_1"}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAccessToken("acct-token"), WithBaseURL(api.URL))
	hook, err := client.Webhooks().Create(context.Background(), CreateWebhook{Table: "orders", Events: []string{"insert"}, URL: "https://x.test/h"})
	if err != nil || hook.Secret != "whsec_1" {
		t.Fatalf("%+v %v", hook, err)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/webhooks" || req.Header.Get("Authorization") != "Bearer acct-token" {
		t.Fatalf("request %+v", req)
	}

	_, err = NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey)).Webhooks().List(context.Background())
	var e *Error
	if !errors.As(err, &e) || e.Code != "access_token_required" {
		t.Fatalf("without an account session: %v", err)
	}
}

func TestSchedulesUseTheAccountSession(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusCreated, map[string]any{
			"id": "s1", "name": "nightly", "cron": "0 2 * * *", "timezone": "Africa/Lagos", "url": "https://x.test/job",
			"body": nil, "enabled": true, "next_run_at": "2026-12-13T01:00:00Z", "secret": "whsec_1",
		}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAccessToken("acct-token"), WithBaseURL(api.URL))
	job, err := client.Schedules().Create(context.Background(), CreateSchedule{Name: "nightly", Cron: "0 2 * * *", Timezone: "Africa/Lagos", URL: "https://x.test/job"})
	if err != nil || job.Secret != "whsec_1" || job.NextRunAt == nil || job.NextRunAt.Hour() != 1 {
		t.Fatalf("%+v %v", job, err)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/schedules" || req.Header.Get("Authorization") != "Bearer acct-token" {
		t.Fatalf("request %+v", req)
	}

	_, err = NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey)).Schedules().List(context.Background())
	var e *Error
	if !errors.As(err, &e) || e.Code != "access_token_required" {
		t.Fatalf("without an account session: %v", err)
	}
}

func TestVerifySchedule(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"id": "9", "type": "schedule", "schedule": "nightly", "scheduled_for": "2026-12-13T01:00:00Z", "body": nil})
	p, err := VerifySchedule(body, sign("whsec_s", time.Now().Unix(), body), "whsec_s", 0)
	if err != nil || p.Schedule != "nightly" || p.ScheduledFor.Hour() != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := VerifySchedule(body, sign("whsec_other", time.Now().Unix(), body), "whsec_s", 0); err == nil {
		t.Fatal("wrong secret accepted")
	}
}

func TestPushSendUsesTheAPIKey(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		answer(w, http.StatusAccepted, map[string]any{"devices": 2, "users": 1}, nil)
	})
	client := NewClient(WithProjectID("proj_1"), WithAPIKey(testAPIKey), WithBaseURL(api.URL))
	sent, err := client.Push().Send(context.Background(), SendPush{ToUserID: "u1", Title: "Order shipped"})
	if err != nil || sent.Devices != 2 || sent.Users != 1 {
		t.Fatalf("%+v %v", sent, err)
	}
	req := api.last(t)
	if req.Path != "/projects/proj_1/push" || req.Header.Get("X-API-Key") != testAPIKey {
		t.Fatalf("request %+v", req)
	}
}
