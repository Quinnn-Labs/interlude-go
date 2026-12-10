package interlude

import (
	"context"
	"net/http"
	"time"
)

// SendEmail is one email to a project's user, by ToUserID or To (their
// address). They must have verified it. HTML, Text or both.
type SendEmail struct {
	ToUserID string `json:"to_user_id,omitempty"`
	To       string `json:"to,omitempty"`
	Subject  string `json:"subject"`
	HTML     string `json:"html,omitempty"`
	Text     string `json:"text,omitempty"`
	ReplyTo  string `json:"reply_to,omitempty"`
}

// SentEmail confirms a send.
type SentEmail struct {
	ToUserID string    `json:"to_user_id"`
	To       string    `json:"to"`
	SentAt   time.Time `json:"sent_at"`
}

// Emails sends email to the project's own verified users (ADR-0046). Needs
// the API key. Each send counts against the plan's monthly allowance.
type Emails struct {
	c    *Client
	path string
	err  error
}

// Emails returns the project's email sender.
func (c *Client) Emails() *Emails {
	projectID, err := c.requireProjectID("Emails")
	return &Emails{c: c, path: "/projects/" + segment(projectID) + "/emails", err: err}
}

// Send sends one email.
func (e *Emails) Send(ctx context.Context, in SendEmail) (*SentEmail, error) {
	if e.err != nil {
		return nil, e.err
	}
	var out SentEmail
	return &out, e.c.t.do(ctx, e.c.serverCredentials(), request{method: http.MethodPost, path: e.path, body: in}, &out)
}
