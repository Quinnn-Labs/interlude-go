package interlude

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Schedule is a scheduled job: on each tick of Cron, read in Timezone,
// Interlude POSTs a signed request to URL (ADR-0047).
type Schedule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Cron is five fields (minute hour day month weekday), or @hourly,
	// @daily, @weekly, @monthly or @yearly.
	Cron string `json:"cron"`
	// Timezone is an IANA name such as "Africa/Lagos".
	Timezone string `json:"timezone"`
	URL      string `json:"url"`
	// Body is the JSON sent with every run, or null.
	Body    json.RawMessage `json:"body"`
	Enabled bool            `json:"enabled"`
	// NextRunAt is the next tick; nil if the expression never fires again.
	NextRunAt *time.Time `json:"next_run_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	// Secret is the signing secret. Set only by Create and RotateSecret:
	// store it then.
	Secret string `json:"secret,omitempty"`
}

// ScheduleRun is one entry in a schedule's run log.
type ScheduleRun struct {
	ID            string     `json:"id"`
	Trigger       string     `json:"trigger"` // schedule or manual
	ScheduledFor  time.Time  `json:"scheduled_for"`
	Status        string     `json:"status"` // pending, succeeded or failed
	Attempts      int        `json:"attempts"`
	LastStatus    *int       `json:"last_status"`
	LastError     *string    `json:"last_error"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at"`
}

// SchedulePayload is the body Interlude POSTs to a schedule's URL.
type SchedulePayload struct {
	// ID is the run's; a retry carries the same one, so use it to skip
	// repeats.
	ID         string `json:"id"`
	Type       string `json:"type"` // always "schedule"
	ScheduleID string `json:"schedule_id"`
	// Schedule is the schedule's name.
	Schedule string `json:"schedule"`
	Trigger  string `json:"trigger"`
	// ScheduledFor is the tick this run is for.
	ScheduledFor time.Time       `json:"scheduled_for"`
	Body         json.RawMessage `json:"body"`
	CreatedAt    time.Time       `json:"created_at"`
}

// CreateSchedule is a new schedule. URL must be https:// and publicly
// reachable; Timezone defaults to UTC.
type CreateSchedule struct {
	Name     string          `json:"name"`
	Cron     string          `json:"cron"`
	Timezone string          `json:"timezone,omitempty"`
	URL      string          `json:"url"`
	Body     json.RawMessage `json:"body,omitempty"`
}

// UpdateSchedule changes a schedule; nil fields are left as they are. Set
// Body to json.RawMessage("null") to clear it.
type UpdateSchedule struct {
	Name     *string         `json:"name,omitempty"`
	Cron     *string         `json:"cron,omitempty"`
	Timezone *string         `json:"timezone,omitempty"`
	URL      *string         `json:"url,omitempty"`
	Body     json.RawMessage `json:"body,omitempty"`
	Enabled  *bool           `json:"enabled,omitempty"`
}

// Schedules manages a project's scheduled jobs. Runs are retried twice over
// a few minutes until your server answers 2xx. Needs the project owner's
// account session.
type Schedules struct {
	c    *Client
	path string
	err  error
}

// Schedules returns the project's scheduled jobs.
func (c *Client) Schedules() *Schedules {
	projectID, err := c.requireProjectID("Schedules")
	return &Schedules{c: c, path: "/projects/" + segment(projectID) + "/schedules", err: err}
}

func (s *Schedules) do(ctx context.Context, r request, v any) error {
	if s.err != nil {
		return s.err
	}
	creds, err := s.c.accountCredentials()
	if err != nil {
		return err
	}
	r.path = s.path + r.path
	return s.c.t.do(ctx, creds, r, v)
}

// Create adds a schedule. The returned Secret is shown only now; check each
// run with VerifySchedule.
func (s *Schedules) Create(ctx context.Context, in CreateSchedule) (*Schedule, error) {
	var out Schedule
	return &out, s.do(ctx, request{method: http.MethodPost, body: in}, &out)
}

// List returns the project's schedules.
func (s *Schedules) List(ctx context.Context) ([]Schedule, error) {
	var out []Schedule
	return out, s.do(ctx, request{method: http.MethodGet}, &out)
}

// Get returns one schedule.
func (s *Schedules) Get(ctx context.Context, id string) (*Schedule, error) {
	var out Schedule
	return &out, s.do(ctx, request{method: http.MethodGet, path: "/" + segment(id)}, &out)
}

// Update changes a schedule, or turns it off and on.
func (s *Schedules) Update(ctx context.Context, id string, in UpdateSchedule) (*Schedule, error) {
	var out Schedule
	return &out, s.do(ctx, request{method: http.MethodPatch, path: "/" + segment(id), body: in}, &out)
}

// RotateSecret replaces the signing secret; the old one stops working at once.
func (s *Schedules) RotateSecret(ctx context.Context, id string) (*Schedule, error) {
	var out Schedule
	return &out, s.do(ctx, request{method: http.MethodPost, path: "/" + segment(id) + "/rotate-secret"}, &out)
}

// Delete removes a schedule. Runs not yet sent are dropped.
func (s *Schedules) Delete(ctx context.Context, id string) error {
	return s.do(ctx, request{method: http.MethodDelete, path: "/" + segment(id)}, nil)
}

// RunNow sends a run within seconds, whether or not the schedule is on.
func (s *Schedules) RunNow(ctx context.Context, id string) (*ScheduleRun, error) {
	var out ScheduleRun
	return &out, s.do(ctx, request{method: http.MethodPost, path: "/" + segment(id) + "/run"}, &out)
}

// Runs returns the schedule's most recent runs, newest first. limit 0 means
// the API's default (50); at most 100.
func (s *Schedules) Runs(ctx context.Context, id string, limit int) ([]ScheduleRun, error) {
	var q url.Values
	if limit > 0 {
		q = url.Values{"limit": {strconv.Itoa(limit)}}
	}
	var out []ScheduleRun
	return out, s.do(ctx, request{method: http.MethodGet, path: "/" + segment(id) + "/runs", query: q}, &out)
}

// VerifySchedule checks that a scheduled job run came from Interlude and is
// recent, and returns its payload. It works exactly like VerifyWebhook.
func VerifySchedule(body []byte, signature, secret string, tolerance time.Duration) (*SchedulePayload, error) {
	var p SchedulePayload
	if err := verifySigned(body, signature, secret, tolerance, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
