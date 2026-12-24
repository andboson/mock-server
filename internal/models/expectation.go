package models

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// MaxDelayMS caps DelayMS: the server deliberately has no WriteTimeout.
const MaxDelayMS = 60000

// emptyPattern is the only Request pattern that matches an empty body or GET query.
const emptyPattern = "^$"

// errNullExpectation reports a null where an expectation is required.
var errNullExpectation = errors.New("is null: expected an object")

// Expectation represents a mock rule containing request matching criteria and the expected response.
type Expectation struct {
	ID           uuid.UUID `json:"id" yaml:"id,omitempty"`
	Name         string    `json:"name,omitempty" yaml:"name,omitempty"`         // display only; never used for matching
	MatchedCount int       `json:"matched_count" yaml:"matched_count,omitempty"` // accepted from exports, but the store starts it at zero
	Times        *int      `json:"times,omitempty" yaml:"times,omitempty"`       // match at most this many requests; nil means unlimited

	// Request matching criteria
	Method         *string           `json:"method,omitempty" yaml:"method,omitempty"`
	Path           *string           `json:"path,omitempty" yaml:"path,omitempty"`
	Request        *string           `json:"request,omitempty" yaml:"request,omitempty"`
	RequestJSON    JSONMessage       `json:"request_json,omitempty" yaml:"request_json,omitempty"`       // JSON value for recursive subset matching of the body; cannot be combined with Request
	RequestHeaders map[string]string `json:"request_headers,omitempty" yaml:"request_headers,omitempty"` // optional request header rules: bare string exact match, "*" presence, "re:" regex, "" not required

	// Response details
	StatusCode      int               `json:"status" yaml:"status"`
	ResponseHeaders map[string]string `json:"headers" yaml:"headers"`
	MockResponse    string            `json:"mock" yaml:"mock"`
	DelayMS         int               `json:"delay_ms,omitempty" yaml:"delay_ms,omitempty"` // wait before responding, 0..MaxDelayMS

	// Fault injection; every field is optional, zero (or unset) means off
	ErrorRate    int  `json:"error_rate,omitempty" yaml:"error_rate,omitempty"`       // percent of matching requests answering with status instead of the normal response; requires a non-2xx status
	Seed         *int `json:"seed,omitempty" yaml:"seed,omitempty"`                   // seeds the per-expectation error sequence, reproducible across restarts; unset means random
	RetryAfter   int  `json:"retry_after,omitempty" yaml:"retry_after,omitempty"`     // seconds sent as Retry-After on 503 responses; requires status 503
	StreamChunks int  `json:"stream_chunks,omitempty" yaml:"stream_chunks,omitempty"` // body written in this many roughly equal chunks with a flush between, 1..1000

	FileSourceOriginal string `json:"-" yaml:"-"` // internal use: original file source if loaded from file

	// Compiled regex patterns for matching
	pathRegex    *regexp.Regexp
	requestRegex *regexp.Regexp
	headerRules  []headerRule

	// Per-expectation error-sequence state; nil when error_rate is off
	fault *faultState
}

// RefreshFault rebuilds the error-sequence state from the current fields.
// The store calls it after validating or merging an expectation, so a seeded
// error_rate gets an RNG whose sequence is identical across restarts. When
// the seed is unchanged the existing state is carried over untouched, so an
// unrelated edit (e.g. a PATCH of only delay_ms or mock) does not restart a
// seeded sequence mid-run.
func (e *Expectation) RefreshFault() {
	if e.ErrorRate > 0 && e.Seed != nil {
		seed := uint64(*e.Seed)
		if e.fault != nil && e.fault.seed == seed {
			return // seed unchanged: keep the running sequence
		}
		e.fault = &faultState{rng: rand.New(rand.NewPCG(seed, seed)), seed: seed}
	} else {
		e.fault = nil
	}
}

// faultState holds the seeded RNG behind error_rate, guarded for concurrent
// requests. A fresh state per expectation keeps the sequence independent of
// the other expectations and reproducible across restarts when seeded. seed
// records the seed the RNG was built from, so RefreshFault can carry the
// state over instead of restarting the sequence when the seed is unchanged.
type faultState struct {
	mu   sync.Mutex
	rng  *rand.Rand
	seed uint64
}

// InjectedError reports whether this request should answer with the
// expectation's status instead of the normal response (error_rate only).
func (e *Expectation) InjectedError() bool {
	if e.ErrorRate <= 0 {
		return false
	}
	if e.fault != nil {
		e.fault.mu.Lock()
		defer e.fault.mu.Unlock()
		return e.fault.rng.IntN(100) < e.ErrorRate
	}
	return rand.IntN(100) < e.ErrorRate
}

// ExpectationPatch carries the fields supplied to PATCH /api/expectation/{id}.
// A nil field was not supplied and keeps the stored expectation's value.
type ExpectationPatch struct {
	ID             uuid.UUID          `json:"id,omitempty"` // ignored; accepted so an exported expectation can be sent back
	Name           *string            `json:"name,omitempty"`
	Times          *int               `json:"times,omitempty"`
	Method         *string            `json:"method,omitempty"`
	Path           *string            `json:"path,omitempty"`
	Request        *string            `json:"request,omitempty"`
	RequestJSON    *JSONMessage       `json:"request_json,omitempty"`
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

// ApplyTo merges the supplied fields of p into e and drops e's compiled
// matching state, which prepare rebuilds from the merged fields.
func (p *ExpectationPatch) ApplyTo(e *Expectation) {
	e.pathRegex = nil
	e.requestRegex = nil
	e.headerRules = nil

	if p.Name != nil {
		e.Name = *p.Name
	}
	if p.Times != nil {
		e.Times = p.Times
	}
	if p.Method != nil {
		e.Method = p.Method
	}
	if p.Path != nil {
		e.Path = p.Path
	}
	if p.Request != nil {
		e.Request = p.Request
	}
	if p.RequestJSON != nil {
		e.RequestJSON = *p.RequestJSON
	}
	if p.RequestHeaders != nil {
		e.RequestHeaders = *p.RequestHeaders
	}
	if p.StatusCode != nil {
		e.StatusCode = *p.StatusCode
	}
	if p.Headers != nil {
		e.ResponseHeaders = *p.Headers
	}
	if p.MockResponse != nil {
		e.MockResponse = *p.MockResponse
		e.FileSourceOriginal = ""
	}
	if p.DelayMS != nil {
		e.DelayMS = *p.DelayMS
	}
	if p.ErrorRate != nil {
		e.ErrorRate = *p.ErrorRate
	}
	if p.Seed != nil {
		e.Seed = p.Seed
	}
	if p.RetryAfter != nil {
		e.RetryAfter = *p.RetryAfter
	}
	if p.StreamChunks != nil {
		e.StreamChunks = *p.StreamChunks
	}
}

// headerRule is one compiled request_headers entry.
type headerRule struct {
	name    string         // lowercased header name
	present bool           // "*" rule: the header must be present, its value unconstrained
	exact   string         // bare string rule: a value must equal this ("" when the rule is not exact)
	regex   *regexp.Regexp // "re:" rule: a value must match this
}

// UnmarshalYAML keeps request_json: null as the value it is in a JSON file. yaml.v2 takes
// most spellings of null for a missing value and skips JSONMessage's own unmarshalers.
func (e *Expectation) UnmarshalYAML(unmarshal func(any) error) error {
	type expectation Expectation // has no UnmarshalYAML, so this does not recurse
	if err := unmarshal((*expectation)(e)); err != nil {
		return err
	}

	var keys map[string]any
	if err := unmarshal(&keys); err != nil {
		return err
	}
	if _, ok := keys["request_json"]; ok && e.RequestJSON == nil {
		e.RequestJSON = JSONMessage("null")
	}

	return nil
}

// NonNull returns the decoded expectations as values, or an error with the position of the first null one.
func NonNull(decoded []*Expectation) ([]Expectation, error) {
	list := make([]Expectation, 0, len(decoded))
	for i, e := range decoded {
		if e == nil {
			return nil, fmt.Errorf("expectation at index %d %w", i, errNullExpectation)
		}
		list = append(list, *e)
	}

	return list, nil
}

func (e *Expectation) String() string {
	method := "*"
	if e.Method != nil {
		method = *e.Method
	}

	path := "*"
	if e.Path != nil {
		path = *e.Path
	}

	request := "*"
	if e.Request != nil {
		request = *e.Request
	}

	return fmt.Sprintf("Expectation(Method=%s, Path=%s, Request=%s, StatusCode=%d)", method, path, request, e.StatusCode)
}

// IncrementMatchedCount bumps the counter; callers must hold the store lock.
func (e *Expectation) IncrementMatchedCount() {
	e.MatchedCount++
}

func (e *Expectation) CreateID() {
	e.ID = uuid.New()
}

// Compile prepares the regular expressions for the Path and Request fields and
// validates request_json. It should be called after loading the Expectation and
// before using Match.
func (e *Expectation) Compile() error {
	if e.Request != nil && e.RequestJSON != nil {
		return errors.New("request and request_json cannot both be set")
	}

	if e.Path != nil && *e.Path != "" && *e.Path != "*" {
		reg, err := regexp.Compile(*e.Path)
		if err != nil {
			return fmt.Errorf("compiling path regex: %w", err)
		}

		e.pathRegex = reg
	}

	if e.Request != nil && *e.Request != "" && *e.Request != "*" {
		reg, err := regexp.Compile(*e.Request)
		if err != nil {
			return fmt.Errorf("compiling request regex: %w", err)
		}

		e.requestRegex = reg
	}

	if e.RequestJSON != nil {
		if _, err := decodeJSONValue(bytes.NewReader(e.RequestJSON)); err != nil {
			return fmt.Errorf("parsing request_json: %w", err)
		}
	}

	for name, rule := range e.RequestHeaders {
		switch {
		case rule == "":
			// not required: imposes no constraint
		case rule == "*":
			e.headerRules = append(e.headerRules, headerRule{name: strings.ToLower(name), present: true})
		case strings.HasPrefix(rule, "re:"):
			reg, err := regexp.Compile(strings.TrimPrefix(rule, "re:"))
			if err != nil {
				return fmt.Errorf("compiling request_headers regex for %q: %w", name, err)
			}
			e.headerRules = append(e.headerRules, headerRule{name: strings.ToLower(name), regex: reg})
		default:
			e.headerRules = append(e.headerRules, headerRule{name: strings.ToLower(name), exact: rule})
		}
	}

	return nil
}

// Match checks if the incoming request details match this Expectation.
func (e *Expectation) Match(method, path, body string, headers http.Header) bool {
	if !e.matchMethod(method) {
		return false
	}

	if !e.matchPath(path) {
		return false
	}

	if e.Request != nil && !e.matchRequestBody(method, body) {
		return false
	}

	if e.RequestJSON != nil && !e.matchRequestJSON(body) {
		return false
	}

	if !e.matchRequestHeaders(headers) {
		return false
	}

	return true
}

// NearMiss reports whether method and path match but the request body or
// headers do not.
func (e *Expectation) NearMiss(method, path, body string, headers http.Header) bool {
	if !e.matchMethod(method) || !e.matchPath(path) {
		return false
	}

	bodyMiss := (e.Request != nil && !e.matchRequestBody(method, body)) ||
		(e.RequestJSON != nil && !e.matchRequestJSON(body))

	return bodyMiss || !e.matchRequestHeaders(headers)
}

// matchRequestHeaders reports whether headers satisfy every compiled
// request_headers rule; with no rules there is no constraint.
func (e *Expectation) matchRequestHeaders(headers http.Header) bool {
	for _, rule := range e.headerRules {
		if !rule.matches(headers) {
			return false
		}
	}

	return true
}

// matches reports whether headers satisfy this rule: the present rule needs
// the header to appear at least once, the other rules need at least one of
// its values to match exactly or against the regex. Header names compare
// case-insensitively, so any spelling of the name counts.
func (r headerRule) matches(headers http.Header) bool {
	for name, values := range headers {
		if !strings.EqualFold(name, r.name) {
			continue
		}

		if r.present {
			if len(values) > 0 {
				return true
			}
			continue
		}

		for _, v := range values {
			if r.regex != nil {
				if r.regex.MatchString(v) {
					return true
				}
			} else if v == r.exact {
				return true
			}
		}
	}

	return false
}

func (e *Expectation) matchPath(path string) bool {
	if e.Path == nil || *e.Path == "" || *e.Path == "*" {
		return true
	}

	if *e.Path == path {
		return true
	}

	if e.pathRegex != nil && e.pathRegex.MatchString(path) {
		return true
	}

	return false
}

func (e *Expectation) matchRequestBody(method, body string) bool {
	if e.Request == nil || *e.Request == "" || *e.Request == "*" {
		return true
	}

	if body == "" || *e.Request == emptyPattern {
		return body == "" && *e.Request == emptyPattern
	}

	if *e.Request == body {
		return true
	}

	// For GET requests, we can treat the body as a query string and compare key-value pairs regardless of order
	if method == http.MethodGet {
		reqQuery, reqErr := url.ParseQuery(body)
		expectedQuery, expErr := url.ParseQuery(*e.Request)
		if reqErr == nil && expErr == nil && compareQueries(reqQuery, expectedQuery) {
			return true
		}
	}

	if e.requestRegex != nil && e.requestRegex.MatchString(body) {
		return true
	}

	return false
}

// matchRequestJSON reports whether body parses as JSON and covers the
// expectation's request_json value; a body that is not valid JSON never matches.
func (e *Expectation) matchRequestJSON(body string) bool {
	got, err := decodeJSONValue(strings.NewReader(body))
	if err != nil {
		return false
	}

	expected, err := decodeJSONValue(bytes.NewReader(e.RequestJSON))
	if err != nil {
		return false
	}

	return jsonSubsetMatch(expected, got)
}

func compareQueries(query url.Values, query2 url.Values) bool {
	if len(query) != len(query2) {
		return false
	}

	for key, values := range query {
		values2, ok := query2[key]
		if !ok {
			return false
		}

		if !slices.Equal(values, values2) {
			return false
		}
	}

	return true
}

func (e *Expectation) matchMethod(method string) bool {
	if e.Method == nil || *e.Method == "" || *e.Method == "*" {
		return true
	}

	return strings.EqualFold(*e.Method, method)
}
