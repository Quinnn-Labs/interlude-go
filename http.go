package interlude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// segment encodes one path segment. Table names, row IDs and object IDs come
// from the caller, and an unencoded "/", "?", "#" or "../" in one would send
// the request, credentials and all, to a different endpoint than the method
// names.
func segment(value string) string {
	return url.PathEscape(value)
}

// tokenSource is where a request's bearer token comes from, and how to renew
// it after the API refuses it.
type tokenSource interface {
	// token returns the token to send, renewed first if it is about to
	// expire. Empty means none.
	token(ctx context.Context) (string, error)
	// renew is called after the API refused rejected. It returns the token to
	// retry with, or "" when there is nothing better to offer.
	renew(ctx context.Context, rejected string) (string, error)
}

// staticToken is a token the caller supplied and the SDK cannot renew.
type staticToken string

func (s staticToken) token(context.Context) (string, error)         { return string(s), nil }
func (s staticToken) renew(context.Context, string) (string, error) { return "", nil }

// credentials is what one request authenticates with. Each field is its own
// header: X-API-Key, X-Publishable-Key, and Authorization: Bearer. endUserIP
// is X-End-User-Ip: the address of the user a server acts for, which the API
// believes only alongside the project's API key (ADR-0054).
type credentials struct {
	apiKey         string
	publishableKey string
	tokens         tokenSource
	endUserIP      string
}

// envelope is every API response: {"data", "meta"} on success,
// {"error": {"code", "message", "details"}} on failure. This file is the one
// place it is unwrapped.
type envelope struct {
	Data json.RawMessage `json:"data"`
	Meta struct {
		HasMore bool `json:"has_more"`
	} `json:"meta"`
	Error *struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	} `json:"error"`
}

// result is a successful response: its data, still encoded, and its meta.
type result struct {
	data    json.RawMessage
	hasMore bool
}

// decode unmarshals the data into v. Numbers in untyped values (rows, summary
// values) decode as json.Number rather than float64, so a bigint column
// survives intact.
func (r result) decode(v any) error {
	if v == nil || len(r.data) == 0 || string(r.data) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(r.data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return &Error{Code: "invalid_response", Message: "could not decode the response: " + err.Error(), cause: err}
	}
	return nil
}

type transport struct {
	baseURL string
	http    *http.Client
}

// request is one API call.
type request struct {
	method string
	path   string
	query  url.Values
	body   any
}

// send sends one request with a fixed bearer token.
func (t *transport) send(ctx context.Context, creds credentials, token string, r request) (result, error) {
	u := t.baseURL + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}

	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return result{}, &Error{Code: "invalid_request", Message: "could not encode the request body: " + err.Error(), cause: err}
		}
		body = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, r.method, u, body)
	if err != nil {
		return result{}, &Error{Code: "invalid_request", Message: err.Error(), cause: err}
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if creds.apiKey != "" {
		req.Header.Set("X-API-Key", creds.apiKey)
	}
	if creds.publishableKey != "" {
		req.Header.Set("X-Publishable-Key", creds.publishableKey)
	}
	if creds.endUserIP != "" {
		req.Header.Set("X-End-User-Ip", creds.endUserIP)
	}

	resp, err := t.http.Do(req)
	if err != nil {
		return result{}, &Error{
			Code:    "network_error",
			Message: "could not reach the Interlude API; check your network connection and base URL",
			cause:   err,
		}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return result{}, &Error{StatusCode: resp.StatusCode, Code: "network_error", Message: "could not read the response", cause: err}
	}

	if resp.StatusCode >= 400 {
		// A proxy in front of the API can answer with HTML or nothing at all,
		// so a body that does not decode still yields an *Error.
		var env envelope
		if json.Unmarshal(raw, &env) == nil && env.Error != nil && env.Error.Code != "" {
			return result{}, &Error{
				StatusCode: resp.StatusCode,
				Code:       env.Error.Code,
				Message:    env.Error.Message,
				Details:    env.Error.Details,
			}
		}
		return result{}, &Error{
			StatusCode: resp.StatusCode,
			Code:       "unknown_error",
			Message:    fmt.Sprintf("request failed with status %d", resp.StatusCode),
		}
	}

	if resp.StatusCode == http.StatusNoContent || len(raw) == 0 {
		return result{}, nil
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return result{}, &Error{StatusCode: resp.StatusCode, Code: "invalid_response", Message: "the API answered with a body that is not JSON", cause: err}
	}
	return result{data: env.Data, hasMore: env.Meta.HasMore}, nil
}

// sendAs sends a request, and if the API refuses the bearer token, renews it
// and sends the request once more.
//
// A token can be revoked before its expiry, and the expiry is judged on this
// machine. The retry is safe for writes: a 401 comes from the API's
// middleware, before any handler ran. Exactly one retry, no loop.
func (t *transport) sendAs(ctx context.Context, creds credentials, r request) (result, error) {
	var token string
	if creds.tokens != nil {
		var err error
		if token, err = creds.tokens.token(ctx); err != nil {
			return result{}, err
		}
	}

	res, err := t.send(ctx, creds, token, r)
	var apiErr *Error
	if err == nil || token == "" || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		return res, err
	}

	renewed, renewErr := creds.tokens.renew(ctx, token)
	if renewErr != nil || renewed == "" || renewed == token {
		return res, err
	}
	return t.send(ctx, creds, renewed, r)
}

// do is sendAs plus decoding the data into v (which may be nil).
func (t *transport) do(ctx context.Context, creds credentials, r request, v any) error {
	res, err := t.sendAs(ctx, creds, r)
	if err != nil {
		return err
	}
	return res.decode(v)
}
