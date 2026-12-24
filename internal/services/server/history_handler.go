package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"
)

// GetHistoryHandler returns received requests as JSON, oldest first.
// Optional query params: limit (newest N entries), since (RFC3339, entries
// recorded strictly after it) and wait (a Go duration): with wait, the call
// blocks until an entry strictly after since is recorded (since absent: after
// the request was received), or answers 200 with the X-Mock-Server: timed-out
// header and the entries so far - an empty array then means the history
// holds no request that arrived in the window. Unknown params are rejected with 400.
func (h *Server) GetHistoryHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for name := range q {
		if name != "limit" && name != "since" && name != "wait" {
			http.Error(w, fmt.Sprintf("unknown query parameter %q", name), http.StatusBadRequest)
			return
		}
	}
	limit, since, wait, err := parseHistoryParams(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if wait > 0 {
		anchor := since
		if anchor.IsZero() {
			// Without since, wait only for requests recorded from now on.
			anchor = time.Now()
		}
		items, arrived, err := h.store.WaitForHistory(r.Context(), anchor, wait, h.shutdownCh)
		switch {
		case errors.Is(err, expectations.ErrTooManyWaiters):
			http.Error(w, "too many waiters", http.StatusServiceUnavailable)
			return
		case err != nil:
			http.Error(w, "Failed to wait for history", http.StatusInternalServerError)
			return
		case !arrived:
			w.Header().Set("X-Mock-Server", "timed-out")
		}
		// limit takes the newest N of the waited entries, as GetHistoryFiltered does.
		if limit > 0 && len(items) > limit {
			items = items[len(items)-limit:]
		}
		writeHistoryEntries(w, items)
		return
	}

	writeHistoryEntries(w, h.store.GetHistoryFiltered(since, limit))
}

// writeHistoryEntries writes items as the bare JSON history array.
func writeHistoryEntries(w http.ResponseWriter, items []models.HistoryItem) {
	entries := make([]models.HistoryEntry, 0, len(items))
	for i := range items {
		entries = append(entries, items[i].Entry())
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(entries); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// parseHistoryParams reads the optional limit, since and wait query params.
// Present-but-empty or repeated params are rejected.
func parseHistoryParams(q url.Values) (limit int, since time.Time, wait time.Duration, err error) {
	if vs := q["limit"]; len(vs) > 0 {
		if len(vs) > 1 {
			return 0, time.Time{}, 0, fmt.Errorf("duplicate limit parameter")
		}
		n, err := strconv.Atoi(vs[0])
		if err != nil || n < 1 {
			return 0, time.Time{}, 0, fmt.Errorf("invalid limit %q: expected a positive integer", vs[0])
		}
		limit = n
	}
	if vs := q["since"]; len(vs) > 0 {
		if len(vs) > 1 {
			return 0, time.Time{}, 0, fmt.Errorf("duplicate since parameter")
		}
		t, err := time.Parse(time.RFC3339, vs[0])
		if err != nil {
			return 0, time.Time{}, 0, fmt.Errorf("invalid since %q: expected RFC3339 like %s", vs[0], time.RFC3339)
		}
		since = t
	}
	if vs := q["wait"]; len(vs) > 0 {
		if len(vs) > 1 {
			return 0, time.Time{}, 0, fmt.Errorf("duplicate wait parameter")
		}
		d, err := time.ParseDuration(vs[0])
		switch {
		case err != nil:
			return 0, time.Time{}, 0, fmt.Errorf("invalid wait %q: expected a duration like \"10s\"; a unit is required", vs[0])
		case d <= 0:
			return 0, time.Time{}, 0, fmt.Errorf("invalid wait %q: wait must be positive", vs[0])
		case d > maxWait:
			return 0, time.Time{}, 0, fmt.Errorf("invalid wait %q: wait must be at most %s", vs[0], maxWait)
		}
		wait = d
	}
	return limit, since, wait, nil
}

// ClearHistoryHandler removes all recorded requests.
func (h *Server) ClearHistoryHandler(w http.ResponseWriter, _ *http.Request) {
	h.store.ClearHistory()
	w.WriteHeader(http.StatusNoContent)
}

// ClearExpectationsHandler removes all expectations.
func (h *Server) ClearExpectationsHandler(w http.ResponseWriter, _ *http.Request) {
	h.store.ClearExpectations()
	w.WriteHeader(http.StatusNoContent)
}
