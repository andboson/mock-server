package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/andboson/mock-server/v2/internal/models"
)

const (
	maxRequestBodyBytes = 10 << 20
	maxNearMisses       = 5
)

// ServeHTTP handles the incoming HTTP request.
func (h *Server) ServeMocks(w http.ResponseWriter, r *http.Request) {
	// Read the body to match against expectations and to create history
	if r.Body == nil {
		r.Body = http.NoBody
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Error reading request body", http.StatusInternalServerError)
		return
	}
	_ = r.Body.Close()

	// Restore the body for HistoryItemFromHTTPRequest
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	bodyStr := string(bodyBytes)

	if r.Method == http.MethodGet {
		bodyStr = r.URL.Query().Encode()
	}

	// Attempt to match
	exp, found := h.store.FindMatch(r.Method, r.URL.Path, bodyStr, r.Header)

	// Create history item
	// We pass a dereferenced request (copy), but since we restored the body, it can be read again.
	// Note: HistoryItemFromHTTPRequest will also read and close the body of the copy.
	if r.URL.Host == "" {
		r.URL.Scheme = "http"
		r.URL.Host = r.Host
	}

	var item *models.HistoryItem
	histItem, err := models.HistoryItemFromHTTPRequest(*r)
	if err != nil {
		log.Printf("Failed to create history item: %v", err)
	} else {
		histItem.MockMatched = found
		if found {
			histItem.BodyMock = exp.MockResponse
			histItem.ExpectationID = exp.ID.String()
			histItem.ExpectationName = exp.Name
		}
		item = histItem
	}

	// Record/proxy mode: forward unmatched non-/api/ requests to the
	// allowlisted upstream; serveProxy owns the history recording here.
	if !found && h.proxy != nil && !strings.HasPrefix(r.URL.Path, "/api/") {
		h.serveProxy(w, r, bodyBytes, bodyStr, item)

		return
	}

	// A match is recorded together with its history entry under a single store
	// lock, so a waiter released by the count can already read the entry.
	// Probe traffic: unmatched /api/* requests are orchestration probes, not
	// application traffic, so they are not recorded. /healthz has its own route
	// and never reaches this handler. A matched expectation is still recorded.
	if found {
		h.store.RecordMatch(exp, item)
	} else if item != nil && !strings.HasPrefix(r.URL.Path, "/api/") {
		h.store.AddHistory(*item)
	}

	if !found {
		w.Header().Set("X-Mock-Server", "unmatched")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "mock-server: no expectation matched %s %s\n", r.Method, r.URL.Path)

		if misses := h.store.FindNearMisses(r.Method, r.URL.Path, bodyStr, r.Header, maxNearMisses); len(misses) > 0 {
			_, _ = fmt.Fprintln(w, "near misses (method and path match, body or headers do not):")
			for _, m := range misses {
				if m.Name != "" {
					_, _ = fmt.Fprintf(w, "- id: %s (name: %s)\n", m.ID, sanitizeName(m.Name))
				} else {
					_, _ = fmt.Fprintf(w, "- id: %s\n", m.ID)
				}
			}
		}

		return
	}

	if exp.DelayMS > 0 {
		timer := time.NewTimer(time.Duration(exp.DelayMS) * time.Millisecond)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
	}

	statusCode := exp.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}

	injected := exp.InjectedError()
	if !injected && exp.ErrorRate > 0 {
		// The expectation's status is the injected error; the normal answer
		// keeps the default 200.
		statusCode = http.StatusOK
	}

	// Write response headers
	for k, v := range exp.ResponseHeaders {
		w.Header().Set(k, v)
	}

	// If no Content-Type header is set, use the Accept header from the request
	if len(exp.ResponseHeaders) == 0 {
		accept := r.Header.Get("Accept")
		w.Header().Set("Content-Type", accept)
	}

	if statusCode == http.StatusServiceUnavailable && exp.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(exp.RetryAfter))
	}

	w.WriteHeader(statusCode)

	// Fault injection: an injected error answers with the expectation's
	// status, written normally and never streamed.
	if injected {
		if _, err := w.Write([]byte(exp.MockResponse)); err != nil {
			log.Printf("Failed to write response: %v", err)
		}
		return
	}

	// Write response body
	if exp.StreamChunks > 1 {
		size := (len(exp.MockResponse) + exp.StreamChunks - 1) / exp.StreamChunks
		flusher, _ := w.(http.Flusher)
		for i := 0; i < len(exp.MockResponse); i += size {
			end := min(i+size, len(exp.MockResponse))
			if _, err := w.Write([]byte(exp.MockResponse[i:end])); err != nil {
				log.Printf("Failed to write response: %v", err)
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		return
	}
	if _, err := w.Write([]byte(exp.MockResponse)); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// sanitizeName turns control characters into spaces so a name stays on one line.
func sanitizeName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
