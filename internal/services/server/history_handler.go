package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/andboson/mock-server/internal/models"
)

// GetHistoryHandler returns received requests as JSON, oldest first.
// Optional query params: limit (newest N entries) and since (RFC3339, entries
// recorded strictly after it). Unknown params are rejected with 400.
func (h *Server) GetHistoryHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for name := range q {
		if name != "limit" && name != "since" {
			http.Error(w, fmt.Sprintf("unknown query parameter %q", name), http.StatusBadRequest)
			return
		}
	}
	limit, since, err := parseHistoryParams(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	items := h.store.GetHistoryFiltered(since, limit)
	entries := make([]models.HistoryEntry, 0, len(items))
	for i := range items {
		entries = append(entries, items[i].Entry())
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(entries); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// parseHistoryParams reads the optional limit and since query params.
// Present-but-empty or repeated params are rejected.
func parseHistoryParams(q url.Values) (limit int, since time.Time, err error) {
	if vs := q["limit"]; len(vs) > 0 {
		if len(vs) > 1 {
			return 0, time.Time{}, fmt.Errorf("duplicate limit parameter")
		}
		n, err := strconv.Atoi(vs[0])
		if err != nil || n < 1 {
			return 0, time.Time{}, fmt.Errorf("invalid limit %q: expected a positive integer", vs[0])
		}
		limit = n
	}
	if vs := q["since"]; len(vs) > 0 {
		if len(vs) > 1 {
			return 0, time.Time{}, fmt.Errorf("duplicate since parameter")
		}
		t, err := time.Parse(time.RFC3339, vs[0])
		if err != nil {
			return 0, time.Time{}, fmt.Errorf("invalid since %q: expected RFC3339 like %s", vs[0], time.RFC3339)
		}
		since = t
	}
	return limit, since, nil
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
