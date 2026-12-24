package client

import (
	"encoding/json"
	"time"
)

// Expectation represents a registered mock expectation.
type Expectation struct {
	ID             string            `json:"id"`
	Name           string            `json:"name,omitempty"`
	MatchedCount   int               `json:"matched_count"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Request        string            `json:"request"`                   // Regex for request body matching
	RequestJSON    json.RawMessage   `json:"request_json,omitempty"`    // JSON value for subset body matching; cannot be combined with Request
	RequestHeaders map[string]string `json:"request_headers,omitempty"` // Header name → rule: exact value, "*" present, "re:<regex>", "" not required
	StatusCode     int               `json:"status"`
	Headers        map[string]string `json:"headers"`
	MockResponse   string            `json:"mock"` // Response body or @filename
	DelayMS        int               `json:"delay_ms,omitempty"`
	ErrorRate      int               `json:"error_rate,omitempty"`    // percent of matching requests answering with status; requires a non-2xx status
	Seed           *int              `json:"seed,omitempty"`          // seeds the error sequence, reproducible across restarts; nil means random
	RetryAfter     int               `json:"retry_after,omitempty"`   // seconds sent as Retry-After on 503; requires status 503
	StreamChunks   int               `json:"stream_chunks,omitempty"` // 0 (default) writes the body in a single write; 1..1000 writes it in this many chunks with a flush between
}

// ExpectationCreate represents the payload to create a new expectation.
type ExpectationCreate struct {
	ID             string            `json:"id,omitempty"` // optional caller-supplied UUID; an existing ID upserts
	Name           string            `json:"name,omitempty"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Request        string            `json:"request,omitempty"`         // Regex for request body matching
	RequestJSON    json.RawMessage   `json:"request_json,omitempty"`    // JSON value for subset body matching; cannot be combined with Request
	RequestHeaders map[string]string `json:"request_headers,omitempty"` // Header name → rule: exact value, "*" present, "re:<regex>", "" not required
	StatusCode     int               `json:"status,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	MockResponse   string            `json:"mock,omitempty"`          // Response body or @filename
	DelayMS        int               `json:"delay_ms,omitempty"`      // 0..60000
	ErrorRate      int               `json:"error_rate,omitempty"`    // 0..100; requires a non-2xx status
	Seed           *int              `json:"seed,omitempty"`          // nil means random
	RetryAfter     int               `json:"retry_after,omitempty"`   // seconds; requires status 503
	StreamChunks   int               `json:"stream_chunks,omitempty"` // 0 (default) off; 1..1000 chunks
}

// ExpectationID response when an expectation is created.
type ExpectationID struct {
	ID string `json:"id"`
}

// ExpectationPatch carries the fields to merge into an existing expectation
// via PATCH; a nil field is left out of the request and keeps its stored value.
type ExpectationPatch struct {
	Name           *string            `json:"name,omitempty"`
	Times          *int               `json:"times,omitempty"`
	Method         *string            `json:"method,omitempty"`
	Path           *string            `json:"path,omitempty"`
	Request        *string            `json:"request,omitempty"`
	RequestJSON    json.RawMessage    `json:"request_json,omitempty"`
	RequestHeaders *map[string]string `json:"request_headers,omitempty"`
	StatusCode     *int               `json:"status,omitempty"`
	Headers        *map[string]string `json:"headers,omitempty"`
	MockResponse   *string            `json:"mock,omitempty"`
	DelayMS        *int               `json:"delay_ms,omitempty"`
	ErrorRate      *int               `json:"error_rate,omitempty"`
	Seed           *int               `json:"seed,omitempty"`
	RetryAfter     *int               `json:"retry_after,omitempty"`
	StreamChunks   *int               `json:"stream_chunks,omitempty"`
}

// MatchStatus represents the status of an expectation Match.
type MatchStatus struct {
	Matched      bool `json:"matched"`
	MatchedCount int  `json:"matched_count"`
	// TimedOut is set when a wait ended without reaching the requested count;
	// check it, not Matched, to know whether WaitForExpectation succeeded.
	TimedOut bool `json:"timed_out,omitempty"`
}

// HistoryFilter narrows GET /api/history. Zero values mean no filter:
// Limit returns only the newest Limit entries, Since only entries recorded
// strictly after Since.
type HistoryFilter struct {
	Limit int
	Since time.Time
}

// HistoryWait is the result of WaitForHistory.
type HistoryWait struct {
	Entries []HistoryEntry
	// TimedOut is set when the wait ended without an entry arriving. The
	// Entries collected so far (possibly none) are then all the history holds
	// for the window; check TimedOut, not len(Entries), to tell it from a success.
	TimedOut bool
}

// HistoryEntry is a request received by the mock server.
type HistoryEntry struct {
	ID              int64               `json:"id"`
	Date            time.Time           `json:"date"`
	Method          string              `json:"method"`
	Path            string              `json:"path"`
	Query           string              `json:"query,omitempty"`
	Headers         map[string][]string `json:"headers"`
	Body            string              `json:"body"`
	Matched         bool                `json:"matched"`
	ExpectationID   string              `json:"expectation_id,omitempty"`
	ExpectationName string              `json:"expectation_name,omitempty"`
	Response        string              `json:"response,omitempty"`
	Curl            string              `json:"curl"`
}
