package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/andboson/mock-server/internal/models"
	"github.com/andboson/mock-server/internal/services/expectations"
	"github.com/andboson/mock-server/internal/templates"

	"github.com/stretchr/testify/require"
)

func newTestServer(t *testing.T) (*Server, *expectations.Store) {
	t.Helper()
	tpls, err := templates.NewTemplates()
	require.NoError(t, err)
	store := expectations.NewStore()

	return NewServer(":0", tpls, store), store
}

func do(srv *Server, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, req)

	return w
}

func TestServer_History_Empty(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(srv, http.MethodGet, "/api/history", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.Equal(t, "[]", strings.TrimSpace(w.Body.String()))
}

func TestServer_History_PopulatedAndClear(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("POST"), Path: strPtr("^/some/path$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	require.Equal(t, http.StatusOK, do(srv, http.MethodPost, "/some/path", `{"a":1}`).Code)
	require.Equal(t, http.StatusNotFound, do(srv, http.MethodGet, "/some/other", "").Code)

	w := do(srv, http.MethodGet, "/api/history", "")
	var entries []models.HistoryEntry
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 2, "API calls must not be recorded")
	require.True(t, entries[0].Matched)
	require.Equal(t, exp.ID.String(), entries[0].ExpectationID)
	require.Equal(t, `{"a":1}`, entries[0].Body)
	require.Equal(t, "/some/path", entries[0].Path)
	require.False(t, entries[1].Matched)
	require.Empty(t, entries[1].ExpectationID)

	require.Equal(t, http.StatusNoContent, do(srv, http.MethodDelete, "/api/history", "").Code)
	w = do(srv, http.MethodGet, "/api/history", "")
	require.Equal(t, "[]", strings.TrimSpace(w.Body.String()))
}

func TestServer_History_Limit(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("^/seq$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	for i := range 3 {
		require.Equal(t, http.StatusOK, do(srv, http.MethodGet, fmt.Sprintf("/seq?n=%d", i), "").Code)
	}

	w := do(srv, http.MethodGet, "/api/history?limit=2", "")
	require.Equal(t, http.StatusOK, w.Code)
	var entries []models.HistoryEntry
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 2)
	require.Equal(t, "n=1", entries[0].Query)
	require.Equal(t, "n=2", entries[1].Query)

	// A limit larger than the history returns all of it.
	w = do(srv, http.MethodGet, "/api/history?limit=99", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 3)

	for _, bad := range []string{"0", "-1", "abc", ""} {
		w = do(srv, http.MethodGet, "/api/history?limit="+bad, "")
		require.Equal(t, http.StatusBadRequest, w.Code, "limit=%s must be rejected", bad)
	}
}

func TestServer_History_Since(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("^/seq$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=0", "").Code)
	mark := time.Now()
	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=1", "").Code)
	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=2", "").Code)

	w := do(srv, http.MethodGet, "/api/history?since="+url.QueryEscape(mark.Format(time.RFC3339Nano)), "")
	require.Equal(t, http.StatusOK, w.Code)
	var entries []models.HistoryEntry
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 2)
	require.Equal(t, "n=1", entries[0].Query)
	require.Equal(t, "n=2", entries[1].Query)

	for _, bad := range []string{"not-a-time", ""} {
		w = do(srv, http.MethodGet, "/api/history?since="+bad, "")
		require.Equal(t, http.StatusBadRequest, w.Code, "since=%s must be rejected", bad)
	}
}

func TestServer_History_DuplicateParams(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{"/api/history?limit=1&limit=2", "/api/history?since=a&since=b"} {
		w := do(srv, http.MethodGet, path, "")
		require.Equal(t, http.StatusBadRequest, w.Code, path)
	}
}

func TestServer_History_ID(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("^/seq$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	getIDs := func() []int64 {
		w := do(srv, http.MethodGet, "/api/history", "")
		require.Equal(t, http.StatusOK, w.Code)
		var entries []models.HistoryEntry
		require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
		ids := make([]int64, len(entries))
		for i, e := range entries {
			ids[i] = e.ID
		}
		return ids
	}

	for i := range 3 {
		require.Equal(t, http.StatusOK, do(srv, http.MethodGet, fmt.Sprintf("/seq?n=%d", i), "").Code)
	}
	ids := getIDs()
	require.Len(t, ids, 3)
	for i := 1; i < len(ids); i++ {
		require.Greater(t, ids[i], ids[i-1], "id must strictly increase")
	}
	last := ids[len(ids)-1]

	require.Equal(t, http.StatusNoContent, do(srv, http.MethodDelete, "/api/history", "").Code)
	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=9", "").Code)

	ids = getIDs()
	require.Len(t, ids, 1)
	require.Greater(t, ids[0], last, "id keeps counting across DELETE /api/history")
}

func TestServer_History_LimitAndSince(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("^/seq$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=0", "").Code)
	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=1", "").Code)
	mark := time.Now()
	for i := 2; i < 5; i++ {
		require.Equal(t, http.StatusOK, do(srv, http.MethodGet, fmt.Sprintf("/seq?n=%d", i), "").Code)
	}

	// since filters first, then limit takes the newest N of the remainder.
	w := do(srv, http.MethodGet, fmt.Sprintf("/api/history?since=%s&limit=2", url.QueryEscape(mark.Format(time.RFC3339Nano))), "")
	require.Equal(t, http.StatusOK, w.Code)
	var entries []models.HistoryEntry
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 2)
	require.Equal(t, "n=3", entries[0].Query)
	require.Equal(t, "n=4", entries[1].Query)
}

func TestServer_History_UnknownParam(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{"/api/history?foo=1", "/api/history?limit=1&foo=1"} {
		w := do(srv, http.MethodGet, path, "")
		require.Equal(t, http.StatusBadRequest, w.Code, path)
		require.Contains(t, w.Body.String(), "foo")
	}
}

func TestServer_History_ExpectationName(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("/named"), Name: "charge-declined", MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/named", "").Code)
	require.Equal(t, http.StatusNotFound, do(srv, http.MethodGet, "/other", "").Code)

	w := do(srv, http.MethodGet, "/api/history", "")
	var entries []models.HistoryEntry
	require.NoError(t, json.NewDecoder(w.Body).Decode(&entries))
	require.Len(t, entries, 2)
	require.Equal(t, "charge-declined", entries[0].ExpectationName)
	require.Equal(t, exp.ID.String(), entries[0].ExpectationID)
	require.Empty(t, entries[1].ExpectationName)
	require.Empty(t, entries[1].ExpectationID)
}

func TestServer_ClearExpectations(t *testing.T) {
	srv, store := newTestServer(t)
	exp := models.Expectation{Path: strPtr("/x"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))
	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/x", "").Code)

	require.Equal(t, http.StatusNoContent, do(srv, http.MethodDelete, "/api/expectations", "").Code)
	w := do(srv, http.MethodGet, "/api/expectations", "")
	require.Equal(t, "[]", strings.TrimSpace(w.Body.String()))
	require.Equal(t, http.StatusNotFound, do(srv, http.MethodGet, "/x", "").Code)
}
