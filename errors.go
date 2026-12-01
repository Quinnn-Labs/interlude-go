package interlude

import (
	"encoding/json"
	"fmt"
)

// Error is every failure the SDK reports for a call: the API's, and the
// SDK's own refusals.
//
// StatusCode is the HTTP status when the API answered. It is 0 when the SDK
// refused to send a request it already knew could not succeed (for example
// "project_id_required"), or when the API could not be reached
// ("network_error"; the underlying error is available through errors.Unwrap,
// so errors.Is(err, context.Canceled) still works).
//
// Code is the API's own error code where one exists ("invalid_token",
// "row_count_mismatch", ...), the same vocabulary the JavaScript and Python
// SDKs use.
type Error struct {
	StatusCode int
	Code       string
	Message    string
	// Details holds the extra facts the API attaches to a few errors, as it
	// sent them. See RowCountMismatch. Nil for every other error.
	Details json.RawMessage

	cause error
}

func (e *Error) Error() string {
	return fmt.Sprintf("interlude: [%s] %s", e.Code, e.Message)
}

// Unwrap returns the transport error behind a "network_error", if any.
func (e *Error) Unwrap() error { return e.cause }

// RowCountMismatch reports, for a "row_count_mismatch" error from
// Table.UpdateMatching or Table.DeleteMatching, how many rows the caller
// expected and how many the filters really matched.
func (e *Error) RowCountMismatch() (expected, actual int64, ok bool) {
	if e.Code != "row_count_mismatch" || len(e.Details) == 0 {
		return 0, 0, false
	}
	var d struct {
		Expected int64 `json:"expected"`
		Actual   int64 `json:"actual"`
	}
	if err := json.Unmarshal(e.Details, &d); err != nil {
		return 0, 0, false
	}
	return d.Expected, d.Actual, true
}

// sdkError is a refusal by the SDK itself, before any request was sent.
func sdkError(code, message string) *Error {
	return &Error{Code: code, Message: message}
}
