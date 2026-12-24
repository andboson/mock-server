package server

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andboson/mock-server/v2/internal/models"
)

// maxRecordedBodyBytes caps the request body of a recording.
// ponytail: a regex takes about 45 times the memory of the body it matches; compare text directly if larger bodies matter.
const maxRecordedBodyBytes = 1 << 20

// errNotRecordable marks a forwarded exchange that cannot be saved as an expectation.
var errNotRecordable = errors.New("not recordable")

// reservedPathChars may stand in a path both literally and percent-encoded, with
// different meanings that the decoded path used for matching does not keep.
const reservedPathChars = "/!$&'()*+,;=:@"

// redactedHeaders are stored as [REDACTED] in saved expectations, compared
// case-insensitively.
var redactedHeaders = map[string]struct{}{
	"Authorization":       {},
	"Cookie":              {},
	"Set-Cookie":          {},
	"Proxy-Authorization": {},
	"X-Api-Key":           {},
}

// unsavedHeaders are dropped when recording a saved expectation: the
// hop-by-hop headers plus Content-Length, which the mock server must not
// replay and lets net/http recompute from the written body.
var unsavedHeaders = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
	"Content-Length":      {},
}

// proxyConfig is the record/proxy mode state: one allowlisted upstream and a
// client that never follows redirects.
type proxyConfig struct {
	base   *url.URL
	client *http.Client
}

// SetProxyTarget enables record/proxy mode with target as the only upstream.
// An empty target is the documented off state (no mode, no log); an invalid
// target disables the mode.
func (s *Server) SetProxyTarget(target string) {
	if target == "" {
		return
	}

	u, err := url.Parse(target)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		log.Printf("invalid PROXY_TARGET %q: record/proxy mode disabled", target)
		return
	}

	s.proxy = &proxyConfig{
		base: u,
		client: &http.Client{
			// The timeout covers the whole exchange including reading the
			// body; 60s is generous for legitimate large/streamed responses
			// while bounding a stalled upstream. A caller that disconnects
			// cancels the request via r.Context() sooner anyway.
			Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// serveProxy forwards an unmatched request to the upstream, returns the
// response as-is and saves it as a new expectation. History is recorded
// matched when the response was saved, unmatched otherwise.
func (s *Server) serveProxy(w http.ResponseWriter, r *http.Request, bodyBytes []byte, bodyStr string, item *models.HistoryItem) {
	// EscapedPath is what the client sent, unless that has a character it must
	// escape: then it re-escapes the decoded path, which forgets how reserved
	// characters were written.
	escaped, raw := r.URL.EscapedPath(), r.URL.RawPath
	if raw != "" && raw != escaped &&
		// url.URL keeps an escaped !'()* escaped, but would also escape a literal one.
		(hasEscapeOf(raw, reservedPathChars) || strings.ContainsAny(raw, "!'()*")) {
		log.Printf("proxy: %s %q not forwarded: the path cannot be sent unchanged", r.Method, raw)
		s.proxyFailed(w, item, "mock-server: proxy cannot forward this path unchanged")

		return
	}

	// JoinPath takes escaped elements.
	target := *s.proxy.base.JoinPath(escaped)
	target.RawQuery = r.URL.RawQuery

	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		s.proxyFailed(w, item, "mock-server: proxy upstream error")
		return
	}
	req.Header = r.Header.Clone()

	resp, err := s.proxy.client.Do(req)
	if err != nil {
		s.proxyFailed(w, item, "mock-server: proxy upstream error")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	// Buffer up to the request-body cap; beyond it the body streams to the
	// client but is not saved.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRequestBodyBytes+1))
	if err != nil {
		s.proxyFailed(w, item, "mock-server: proxy upstream error")
		return
	}

	for name, values := range resp.Header {
		for _, v := range values {
			w.Header().Add(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	_, _ = w.Write(data)
	if len(data) > maxRequestBodyBytes {
		_, _ = io.Copy(w, resp.Body)
		s.notSaved(r, item, fmt.Errorf("%w: response body over %d bytes", errNotRecordable, maxRequestBodyBytes))

		return
	}

	exp, err := newRecording(r, bodyBytes, bodyStr, resp, data)
	if err == nil {
		err = s.store.AddExpectation(exp)
	}
	if err != nil {
		s.notSaved(r, item, err)

		return
	}

	if item != nil {
		item.MockMatched = true
		item.ExpectationID = exp.ID.String()
		item.BodyMock = exp.MockResponse
	}
	s.store.RecordMatch(exp, item)
}

// notSaved logs why a forwarded response was not recorded and keeps its history entry unmatched.
func (s *Server) notSaved(r *http.Request, item *models.HistoryItem, reason error) {
	log.Printf("proxy: response to %s %q not saved: %v", r.Method, r.URL.EscapedPath(), reason)
	if item != nil {
		s.store.AddHistory(*item)
	}
}

// proxyFailed answers 502 and records the history entry as unmatched.
func (s *Server) proxyFailed(w http.ResponseWriter, item *models.HistoryItem, message string) {
	if item != nil {
		s.store.AddHistory(*item)
	}
	http.Error(w, message, http.StatusBadGateway)
}

// savedHeaders maps upstream response headers for storage: hop-by-hop headers
// and Content-Length are dropped, redacted names become [REDACTED].
func savedHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for name, values := range h {
		// Canonicalize so lookups stay case-insensitive even for names that
		// are not already http.Header-canonical.
		canonical := textproto.CanonicalMIMEHeaderKey(name)
		// Redaction wins over the hop-by-hop drop: Proxy-Authorization is in
		// both lists and the brief requires it stored as [REDACTED].
		if _, redact := redactedHeaders[canonical]; redact {
			out[name] = "[REDACTED]"
			continue
		}
		if _, skip := unsavedHeaders[canonical]; skip {
			continue
		}
		out[name] = strings.Join(values, ", ")
	}

	return out
}

// newRecording builds the expectation that answers exactly the request r with the upstream response.
// It refuses what an expectation cannot tell apart or store, because a wrong replay is worse than none.
func newRecording(r *http.Request, body []byte, matchInput string, resp *http.Response, data []byte) (*models.Expectation, error) {
	if r.Method != http.MethodGet && r.URL.RawQuery != "" {
		return nil, fmt.Errorf("%w: the query of a non-GET request cannot be matched", errNotRecordable)
	}
	if r.Method == http.MethodGet && len(body) > 0 {
		return nil, fmt.Errorf("%w: the body of a GET request cannot be matched", errNotRecordable)
	}

	if hasEscapeOf(r.URL.EscapedPath(), reservedPathChars) {
		return nil, fmt.Errorf("%w: the path escapes a reserved character, which matching cannot tell from the literal one", errNotRecordable)
	}

	// RuneError also finds invalid bytes; a regex cannot tell those from a real U+FFFD.
	if strings.ContainsRune(matchInput, utf8.RuneError) || strings.ContainsRune(r.URL.Path, utf8.RuneError) {
		return nil, fmt.Errorf("%w: the request path, query or body is not text", errNotRecordable)
	}
	if len(body) > maxRecordedBodyBytes {
		return nil, fmt.Errorf("%w: request body over %d bytes", errNotRecordable, maxRecordedBodyBytes)
	}

	headers := savedHeaders(resp.Header)
	for name, value := range headers {
		if !utf8.ValidString(value) {
			return nil, fmt.Errorf("%w: response header %s is not text", errNotRecordable, name)
		}
	}
	mock, err := decodeBody(resp.Header.Get("Content-Encoding"), data)
	if err != nil {
		return nil, err
	}
	delete(headers, "Content-Encoding")

	return &models.Expectation{
		Method:          new(r.Method),
		Path:            new(exactPattern(r.URL.Path)),
		Request:         new(exactPattern(matchInput)),
		StatusCode:      resp.StatusCode,
		ResponseHeaders: headers,
		MockResponse:    mock,
	}, nil
}

// hasEscapeOf reports whether the escaped path percent-encodes one of chars.
func hasEscapeOf(escaped, chars string) bool {
	for i := 0; i+2 < len(escaped); i++ {
		if escaped[i] != '%' {
			continue
		}
		if c, err := url.PathUnescape(escaped[i : i+3]); err == nil && strings.Contains(chars, c) {
			return true
		}
	}

	return false
}

// exactPattern returns a regex that matches only s; for an empty s that is "^$".
func exactPattern(s string) string {
	return "^" + regexp.QuoteMeta(s) + "$"
}

// decodeBody returns the response body as text that survives a JSON export.
func decodeBody(encoding string, data []byte) (string, error) {
	switch strings.ToLower(encoding) {
	case "", "identity":
	case "gzip":
		if len(data) == 0 {
			break // e.g. a HEAD response
		}
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return "", fmt.Errorf("%w: decoding gzip: %w", errNotRecordable, err)
		}
		if data, err = io.ReadAll(io.LimitReader(zr, maxRequestBodyBytes+1)); err != nil {
			return "", fmt.Errorf("%w: decoding gzip: %w", errNotRecordable, err)
		}
		if len(data) > maxRequestBodyBytes {
			return "", fmt.Errorf("%w: decoded body over %d bytes", errNotRecordable, maxRequestBodyBytes)
		}
	default:
		return "", fmt.Errorf("%w: unsupported Content-Encoding %q", errNotRecordable, encoding)
	}

	if !utf8.Valid(data) {
		return "", fmt.Errorf("%w: the body is not text", errNotRecordable)
	}
	// An exported config would read a leading "@" as a file path.
	if bytes.HasPrefix(data, []byte("@")) {
		return "", fmt.Errorf("%w: the body starts with \"@\"", errNotRecordable)
	}

	return string(data), nil
}
