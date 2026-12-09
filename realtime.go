package interlude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RowChange is one change to a table's rows, as Table.Listen delivers it.
type RowChange struct {
	// Type is "insert", "update" or "delete".
	Type  string `json:"type"`
	Table string `json:"table"`
	// Record is the row as the caller may read it now. Nil for a delete.
	Record Row `json:"record"`
	// OldRecord is {"id": ...} for a delete. Nil otherwise.
	OldRecord Row `json:"old_record"`
}

// SetRealtime turns realtime on or off for the table. Until it is on, Listen
// fails with "realtime_not_enabled". Needs the project owner's account
// session, like SetAccess.
func (t *Table) SetRealtime(ctx context.Context, enabled bool) error {
	if t.err != nil {
		return t.err
	}
	_, err := t.t.sendAs(ctx, t.creds(), request{
		method: http.MethodPut,
		path:   t.tables + "/" + segment(t.name) + "/realtime",
		body:   map[string]bool{"enabled": enabled},
	})
	return err
}

// Listen calls fn for each change to the table's rows that the caller may
// read, until ctx is done (it then returns ctx.Err()) or the stream cannot
// continue (an *Error such as "realtime_not_enabled"). With the API key every
// change arrives; as an end user (UserScope.Table) only rows the table's
// access rules let them read. events limits which kinds arrive: "insert",
// "update", "delete"; none means all three.
//
//	err := client.Table("orders").Listen(ctx, []string{"insert"}, func(c interlude.RowChange) {
//		notifyKitchen(c.Record)
//	})
//
// It reconnects by itself; changes made while it was disconnected are not
// replayed. fn runs on Listen's goroutine, one change at a time.
func (t *Table) Listen(ctx context.Context, events []string, fn func(RowChange)) error {
	if t.err != nil {
		return t.err
	}
	q := url.Values{}
	if len(events) > 0 {
		for _, e := range events {
			switch strings.ToLower(e) {
			case "insert", "update", "delete":
			default:
				return sdkError("invalid_events", "events must be one or more of insert, update, delete")
			}
		}
		q.Set("events", strings.ToLower(strings.Join(events, ",")))
	}
	path := t.tables + "/" + segment(t.name) + "/changes"

	backoff := time.Second
	for {
		closed, err := t.listenOnce(ctx, path, q, fn, func() { backoff = time.Second })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var apiErr *Error
		if errors.As(err, &apiErr) && fatalStreamStatus(apiErr.StatusCode) {
			return err
		}
		if closed {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func fatalStreamStatus(code int) bool {
	switch code {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
		return true
	}
	return false
}

// listenOnce holds one connection. closed reports that the server asked the
// client to reconnect now.
func (t *Table) listenOnce(ctx context.Context, path string, q url.Values, fn func(RowChange), ready func()) (closed bool, err error) {
	creds := t.creds()
	var token string
	if creds.tokens != nil {
		if token, err = creds.tokens.token(ctx); err != nil {
			return false, err
		}
	}
	u := t.t.baseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, &Error{Code: "invalid_request", Message: err.Error(), cause: err}
	}
	req.Header.Set("Accept", "text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if creds.apiKey != "" {
		req.Header.Set("X-API-Key", creds.apiKey)
	}
	if creds.publishableKey != "" {
		req.Header.Set("X-Publishable-Key", creds.publishableKey)
	}

	// The client's overall timeout would end every stream; the connection
	// itself is still the client's.
	streaming := *t.t.http
	streaming.Timeout = 0
	resp, err := streaming.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		apiErr := &Error{StatusCode: resp.StatusCode, Code: "unknown_error", Message: "realtime request failed"}
		var env envelope
		if json.Unmarshal(raw, &env) == nil && env.Error != nil {
			apiErr.Code, apiErr.Message = env.Error.Code, env.Error.Message
		}
		if resp.StatusCode == http.StatusUnauthorized && token != "" {
			if renewed, rerr := creds.tokens.renew(ctx, token); rerr == nil && renewed != "" && renewed != token {
				return true, nil
			}
		}
		return false, apiErr
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	var event string
	var data []string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[5:], " "))
		case line == "":
			switch event {
			case "ready":
				ready()
			case "close":
				return true, nil
			case "insert", "update", "delete":
				var c RowChange
				if json.Unmarshal([]byte(strings.Join(data, "\n")), &c) == nil {
					fn(c)
				}
			}
			event, data = "", nil
		}
	}
	return false, sc.Err()
}
