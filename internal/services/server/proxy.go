package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
)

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
	target := *s.proxy.base.JoinPath(r.URL.Path)
	target.RawQuery = r.URL.RawQuery

	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		s.proxyFailed(w, item)
		return
	}
	req.Header = r.Header.Clone()

	resp, err := s.proxy.client.Do(req)
	if err != nil {
		s.proxyFailed(w, item)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	// Buffer up to the request-body cap; beyond it the body streams to the
	// client but is not saved.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRequestBodyBytes+1))
	if err != nil {
		s.proxyFailed(w, item)
		return
	}

	for name, values := range resp.Header {
		for _, v := range values {
			w.Header().Add(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	if len(data) > maxRequestBodyBytes {
		// Streamed beyond the cap: returned as-is, not saved; history stays unmatched.
		_, _ = w.Write(data)
		_, _ = io.Copy(w, resp.Body)
		if item != nil {
			s.store.AddHistory(*item)
		}

		return
	}
	_, _ = w.Write(data)

	exp := &models.Expectation{
		StatusCode:   resp.StatusCode,
		MockResponse: string(data),
	}
	method := r.Method
	exp.Method = &method
	path := r.URL.Path
	exp.Path = &path
	if json.Valid([]byte(bodyStr)) {
		exp.RequestJSON = models.JSONMessage(bodyStr)
	} else {
		exp.Request = &bodyStr
	}
	exp.ResponseHeaders = savedHeaders(resp.Header)

	if strings.HasPrefix(exp.MockResponse, "@") {
		err = errAtResponse
	} else {
		err = s.store.AddExpectation(exp)
	}
	if err != nil {
		log.Printf("proxy: saving recorded expectation failed: %v", err)
		if item != nil {
			s.store.AddHistory(*item)
		}

		return
	}

	if item != nil {
		item.MockMatched = true
		item.ExpectationID = exp.ID.String()
		item.BodyMock = exp.MockResponse
	}
	s.store.RecordMatch(exp, item)
}

// proxyFailed answers 502 and records the history entry as unmatched.
func (s *Server) proxyFailed(w http.ResponseWriter, item *models.HistoryItem) {
	if item != nil {
		s.store.AddHistory(*item)
	}
	http.Error(w, "mock-server: proxy upstream error", http.StatusBadGateway)
}

// errAtResponse marks a response that an exported config would read as a file path.
var errAtResponse = errors.New(`response body starts with "@"`)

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
