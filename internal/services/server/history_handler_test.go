package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"
	"github.com/andboson/mock-server/v2/internal/templates"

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

// historyWaitResult is the answer of a GET /api/history?wait= request.
type historyWaitResult struct {
	status  int
	entries []models.HistoryEntry
	header  http.Header
	err     error
}

// startHistoryWaiter issues GET /api/history?query and reports the response
// on the returned channel. Cancelling the returned context ends the request
// like a client disconnect.
func startHistoryWaiter(t *testing.T, base, query string) (<-chan historyWaitResult, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	u := base + "/api/history"
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	require.NoError(t, err)

	out := make(chan historyWaitResult, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			out <- historyWaitResult{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		var entries []models.HistoryEntry
		_ = json.NewDecoder(resp.Body).Decode(&entries)
		out <- historyWaitResult{status: resp.StatusCode, entries: entries, header: resp.Header}
	}()
	return out, cancel
}

// awaitHistoryWaiter collects a history waiter result, failing the test
// instead of hanging.
func awaitHistoryWaiter(t *testing.T, ch <-chan historyWaitResult, after time.Duration) historyWaitResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(after):
		t.Fatal("history waiter did not finish in time")
		return historyWaitResult{}
	}
}

func TestServer_HistoryWait_Arrival(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	addWaitExp(t, store, 0, nil)

	ch, cancel := startHistoryWaiter(t, base, "wait=30s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	postHook(t, base)

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.entries, 1)
	require.Equal(t, "/hook", r.entries[0].Path)
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_UnmatchedArrival(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)

	ch, cancel := startHistoryWaiter(t, base, "wait=30s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	// No expectation matches: only AddHistory's signal can wake the wait —
	// the never-pre-registered webhook case from #52.
	resp, err := http.Post(base+"/unregistered", "text/plain", strings.NewReader(`{}`))
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	_ = resp.Body.Close()

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.entries, 1)
	require.Equal(t, "/unregistered", r.entries[0].Path)
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_TimeoutConfirmsAbsence(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)

	ch, cancel := startHistoryWaiter(t, base, "wait=300ms")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Empty(t, r.entries, "an empty array is the confirmed-absence answer")
	require.Equal(t, "timed-out", r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_SinceArrival(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	addWaitExp(t, store, 0, nil)

	// Recorded before the wait starts: must not release it nor appear in the answer.
	postHook(t, base)
	mark := time.Now() // after the first entry was recorded
	time.Sleep(2 * time.Millisecond)
	require.Eventually(t, func() bool { return len(store.GetHistory(false)) == 1 }, 5*time.Second, 5*time.Millisecond)

	ch, cancel := startHistoryWaiter(t, base, "wait=30s&since="+url.QueryEscape(mark.Format(time.RFC3339Nano)))
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	postHook(t, base)

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.entries, 1, "only entries strictly after since")
	require.Equal(t, "/hook", r.entries[0].Path)
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_Limit(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("^/seq$"), MockResponse: "ok"}
	require.NoError(t, store.AddExpectation(&exp))

	require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/seq?n=0", "").Code)
	mark := time.Now()
	for i := range 3 {
		require.Equal(t, http.StatusOK, do(srv, http.MethodGet, fmt.Sprintf("/seq?n=%d", i+1), "").Code)
	}

	// The entries already satisfy the wait, so the answer comes at once.
	ch, cancel := startHistoryWaiter(t, base, "wait=30s&limit=2&since="+url.QueryEscape(mark.Format(time.RFC3339Nano)))
	t.Cleanup(cancel)

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.entries, 2, "limit takes the newest N of the waited entries")
	require.Equal(t, "n=2", r.entries[0].Query)
	require.Equal(t, "n=3", r.entries[1].Query)
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_NoSinceAnchorsAtReceipt(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	addWaitExp(t, store, 0, nil)

	// A request recorded before the wait must not answer it: the wait only
	// covers requests received from now on.
	postHook(t, base)
	require.Eventually(t, func() bool { return len(store.GetHistory(false)) == 1 }, 5*time.Second, 5*time.Millisecond)

	ch, cancel := startHistoryWaiter(t, base, "wait=30s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	postHook(t, base)

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, r.entries, 1)
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_HistoryWait_Validation(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, bad := range []string{"abc", "0", "-1s", "61s", ""} {
		w := do(srv, http.MethodGet, "/api/history?wait="+bad, "")
		require.Equal(t, http.StatusBadRequest, w.Code, "wait=%s must be rejected", bad)
	}
	w := do(srv, http.MethodGet, "/api/history?wait=1s&wait=2s", "")
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServer_HistoryWait_SharesWaiterCapWithExpectations(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	const blocked = 64
	for range blocked {
		ch, cancel := startWaiter(t, base, id, "wait=60s")
		t.Cleanup(cancel)
		_ = ch
	}
	require.Eventually(t, func() bool { return store.Waiting() == blocked }, 30*time.Second, 5*time.Millisecond)

	// The cap is shared: a history wait that would block gets 503.
	ch, cancel := startHistoryWaiter(t, base, "wait=60s")
	t.Cleanup(cancel)
	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusServiceUnavailable, r.status)

	// A history wait answerable at once is neither counted nor refused. (A
	// recorded entry, not a request: a request would match the expectation
	// and release the blocked waiters.)
	store.AddHistory(models.HistoryItem{Date: time.Now()})
	w := do(srv, http.MethodGet, "/api/history?wait=60s&since="+url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339Nano)), "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, blocked, store.Waiting())
}

func TestServer_HistoryWait_DisconnectFreesSlot(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)

	ch, cancel := startHistoryWaiter(t, base, "wait=60s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	cancel() // the caller disconnects
	r := awaitHistoryWaiter(t, ch, 5*time.Second)
	require.Error(t, r.err)

	require.Eventually(t, func() bool { return store.Waiting() == 0 }, 5*time.Second, 5*time.Millisecond)
}

func TestServer_HistoryWait_ShutdownAnswersPendingWait(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)

	ch, cancel := startHistoryWaiter(t, base, "wait=60s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	require.NoError(t, srv.Stop(shutdownCtx))

	r := awaitHistoryWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Empty(t, r.entries)
	require.Equal(t, "timed-out", r.header.Get("X-Mock-Server"))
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
