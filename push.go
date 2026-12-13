package interlude

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// SendPush is a notification to one or more of the project's users. Give
// ToUserID, ToUserIDs (up to 1000) or both.
type SendPush struct {
	ToUserID  string   `json:"to_user_id,omitempty"`
	ToUserIDs []string `json:"to_user_ids,omitempty"`
	Title     string   `json:"title,omitempty"`
	Body      string   `json:"body,omitempty"`
	// URL is opened when the notification is tapped.
	URL string `json:"url,omitempty"`
	// Icon and Image are web only; Badge is the iOS app icon's count.
	Icon  string `json:"icon,omitempty"`
	Image string `json:"image,omitempty"`
	Badge *int   `json:"badge,omitempty"`
	// Tag makes a newer notification replace an older one.
	Tag  string         `json:"tag,omitempty"`
	Data map[string]any `json:"data,omitempty"`
	// TTL is how long, in seconds, a platform may hold it for an offline
	// device. 0 means a day.
	TTL int `json:"ttl,omitempty"`
}

// PushSent says how far a send reached.
type PushSent struct {
	Devices int `json:"devices"`
	Users   int `json:"users"`
}

// PushDevice is one registered device. Its token is never returned.
type PushDevice struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	Platform   string    `json:"platform"` // web, ios or android
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// PushDevices is the project's devices, counted per platform.
type PushDevices struct {
	Counts  map[string]int `json:"counts"`
	Devices []PushDevice   `json:"devices"`
}

// Push sends notifications to the project's users (ADR-0048): Web Push,
// APNs and FCM, straight to each platform. Needs the API key. Devices are
// registered by your apps with the JavaScript SDK.
type Push struct {
	c    *Client
	path string
	err  error
}

// Push returns the project's push sender.
func (c *Client) Push() *Push {
	projectID, err := c.requireProjectID("Push")
	return &Push{c: c, path: "/projects/" + segment(projectID) + "/push", err: err}
}

func (p *Push) do(ctx context.Context, r request, v any) error {
	if p.err != nil {
		return p.err
	}
	r.path = p.path + r.path
	return p.c.t.do(ctx, p.c.serverCredentials(), r, v)
}

// Send queues a notification to every device of the users, on the platforms
// the project has set up.
//
//	sent, err := client.Push().Send(ctx, interlude.SendPush{
//		ToUserID: order.UserID, Title: "Order shipped", URL: "/orders/" + order.ID,
//	})
func (p *Push) Send(ctx context.Context, in SendPush) (*PushSent, error) {
	var out PushSent
	return &out, p.do(ctx, request{method: http.MethodPost, body: in}, &out)
}

// Devices lists the project's devices; userID "" means everyone's.
func (p *Push) Devices(ctx context.Context, userID string) (*PushDevices, error) {
	var q url.Values
	if userID != "" {
		q = url.Values{"user_id": {userID}}
	}
	var out PushDevices
	return &out, p.do(ctx, request{method: http.MethodGet, path: "/devices", query: q}, &out)
}

// UnregisterDevice forgets a device by its token.
func (p *Push) UnregisterDevice(ctx context.Context, token string) error {
	return p.do(ctx, request{method: http.MethodPost, path: "/devices/unregister", body: map[string]string{"token": token}}, nil)
}
