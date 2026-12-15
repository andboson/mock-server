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
func parseHistoryParams(q url.Values) (limit int, since time.Time, err error) {
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, time.Time{}, fmt.Errorf("invalid limit %q: expected a positive integer", v)
		}
		limit = n
	}
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return 0, time.Time{}, fmt.Errorf("invalid since %q: expected RFC3339 like %s", v, "2006-01-02T15:04:05Z07:00")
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
