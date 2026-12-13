package interlude

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Webhook is one URL that receives a table's changes.
type Webhook struct {
	ID        string    `json:"id"`
	Table     string    `json:"table"`
	Events    []string  `json:"events"`
	URL       string    `json:"url"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Secret is the signing secret. Set only by Create and RotateSecret:
	// store it then.
	Secret string `json:"secret,omitempty"`
}

// WebhookDelivery is one entry in a webhook's delivery log.
type WebhookDelivery struct {
	ID            string     `json:"id"`
	Event         string     `json:"event"`
	Status        string     `json:"status"` // pending, delivered or failed
	Attempts      int        `json:"attempts"`
	LastStatus    *int       `json:"last_status"`
	LastError     *string    `json:"last_error"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	CreatedAt     time.Time  `json:"created_at"`
	DeliveredAt   *time.Time `json:"delivered_at"`
}

// WebhookPayload is the body Interlude POSTs to a webhook's URL.
type WebhookPayload struct {
	// ID is the delivery's; a retry carries the same one, so use it to skip
	// repeats.
	ID        string `json:"id"`
	WebhookID string `json:"webhook_id"`
	Type      string `json:"type"`
	Table     string `json:"table"`
	// Record is the row after an insert or update; nil for a delete.
	Record Row `json:"record"`
	// OldRecord is the row before an update or delete; nil for an insert.
	OldRecord Row `json:"old_record"`
	// Truncated is true when the row was too large to send: only id is set.
	Truncated bool      `json:"truncated"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateWebhook is a new webhook. URL must be https:// and publicly reachable.
type CreateWebhook struct {
	Table  string   `json:"table"`
	Events []string `json:"events"`
	URL    string   `json:"url"`
}

// UpdateWebhook changes a webhook; nil fields are left as they are.
type UpdateWebhook struct {
	Events  []string `json:"events,omitempty"`
	URL     *string  `json:"url,omitempty"`
	Enabled *bool    `json:"enabled,omitempty"`
}

// Webhooks manages a project's webhooks: each insert, update or delete on a
// table POSTed to your server, signed, and retried for about a day until it
// answers 2xx. Needs the project owner's account session.
type Webhooks struct {
	c    *Client
	path string
	err  error
}

// Webhooks returns the project's webhooks.
func (c *Client) Webhooks() *Webhooks {
	projectID, err := c.requireProjectID("Webhooks")
	return &Webhooks{c: c, path: "/projects/" + segment(projectID) + "/webhooks", err: err}
}

func (w *Webhooks) do(ctx context.Context, r request, v any) error {
	if w.err != nil {
		return w.err
	}
	creds, err := w.c.accountCredentials()
	if err != nil {
		return err
	}
	r.path = w.path + r.path
	return w.c.t.do(ctx, creds, r, v)
}

// Create adds a webhook. The returned Secret is shown only now; check each
// request with VerifyWebhook.
func (w *Webhooks) Create(ctx context.Context, in CreateWebhook) (*Webhook, error) {
	var out Webhook
	return &out, w.do(ctx, request{method: http.MethodPost, body: in}, &out)
}

// List returns the project's webhooks.
func (w *Webhooks) List(ctx context.Context) ([]Webhook, error) {
	var out []Webhook
	return out, w.do(ctx, request{method: http.MethodGet}, &out)
}

// Get returns one webhook.
func (w *Webhooks) Get(ctx context.Context, id string) (*Webhook, error) {
	var out Webhook
	return &out, w.do(ctx, request{method: http.MethodGet, path: "/" + segment(id)}, &out)
}

// Update changes a webhook's events or URL, or turns it off and on.
func (w *Webhooks) Update(ctx context.Context, id string, in UpdateWebhook) (*Webhook, error) {
	var out Webhook
	return &out, w.do(ctx, request{method: http.MethodPatch, path: "/" + segment(id), body: in}, &out)
}

// RotateSecret replaces the signing secret; the old one stops working at once.
func (w *Webhooks) RotateSecret(ctx context.Context, id string) (*Webhook, error) {
	var out Webhook
	return &out, w.do(ctx, request{method: http.MethodPost, path: "/" + segment(id) + "/rotate-secret"}, &out)
}

// Delete removes a webhook. Deliveries still waiting are dropped.
func (w *Webhooks) Delete(ctx context.Context, id string) error {
	return w.do(ctx, request{method: http.MethodDelete, path: "/" + segment(id)}, nil)
}

// Deliveries returns the webhook's most recent deliveries, newest first.
// limit 0 means the API's default (50); at most 100.
func (w *Webhooks) Deliveries(ctx context.Context, id string, limit int) ([]WebhookDelivery, error) {
	var q url.Values
	if limit > 0 {
		q = url.Values{"limit": {strconv.Itoa(limit)}}
	}
	var out []WebhookDelivery
	return out, w.do(ctx, request{method: http.MethodGet, path: "/" + segment(id) + "/deliveries", query: q}, &out)
}

// VerifyWebhook checks that a request came from Interlude and is no older
// than tolerance (0 means five minutes), and returns its payload. body is the
// request body exactly as received; signature is its Interlude-Signature
// header. The error is an *Error with code "invalid_signature".
//
//	body, _ := io.ReadAll(r.Body)
//	event, err := interlude.VerifyWebhook(body, r.Header.Get("Interlude-Signature"), secret, 0)
//	if err != nil {
//		http.Error(w, "bad signature", http.StatusUnauthorized)
//		return
//	}
func VerifyWebhook(body []byte, signature, secret string, tolerance time.Duration) (*WebhookPayload, error) {
	var p WebhookPayload
	if err := verifySigned(body, signature, secret, tolerance, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// verifySigned checks an Interlude-Signature header against body and decodes
// body into v. Webhook deliveries and scheduled job runs are signed the same
// way.
func verifySigned(body []byte, signature, secret string, tolerance time.Duration, v any) error {
	invalid := func(why string) error { return sdkError("invalid_signature", "webhook signature is not valid: "+why) }
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	var t, v1 string
	for _, part := range strings.Split(signature, ",") {
		k, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			t = val
		case "v1":
			v1 = val
		}
	}
	if t == "" || v1 == "" {
		return invalid("the Interlude-Signature header is missing or malformed")
	}
	sent, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return invalid("the Interlude-Signature header is malformed")
	}
	if math.Abs(float64(time.Now().Unix()-sent)) > tolerance.Seconds() {
		return invalid("the request is too old, or this machine's clock is wrong")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t + "."))
	mac.Write(body)
	got, err := hex.DecodeString(v1)
	if err != nil || !hmac.Equal(mac.Sum(nil), got) {
		return invalid("it does not match this secret")
	}
	if err := json.Unmarshal(body, v); err != nil {
		return invalid("the body is not JSON")
	}
	return nil
}
