package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/require"
)

// newWaitServer serves srv on a real listener so tests can drive waiters,
// disconnects and shutdown over HTTP. It returns the base URL.
func newWaitServer(t *testing.T, srv *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.server.Serve(ln) }()
	t.Cleanup(func() { _ = srv.server.Close() })
	return "http://" + ln.Addr().String()
}

type waiterResult struct {
	status int
	body   map[string]any
	header http.Header
	err    error
}

// startWaiter issues GET /api/expectation/{id}?query and reports the response
// on the returned channel. Cancelling the returned context ends the request
// like a client disconnect.
func startWaiter(t *testing.T, base, id, query string) (<-chan waiterResult, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	u := base + "/api/expectation/" + id
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	require.NoError(t, err)

	out := make(chan waiterResult, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			out <- waiterResult{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		out <- waiterResult{status: resp.StatusCode, body: body, header: resp.Header}
	}()
	return out, cancel
}

// awaitWaiter collects a waiter result, failing the test instead of hanging.
func awaitWaiter(t *testing.T, ch <-chan waiterResult, after time.Duration) waiterResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(after):
		t.Fatal("waiter did not finish in time")
		return waiterResult{}
	}
}

func addWaitExp(t *testing.T, store *expectations.Store, delayMS int, times *int) string {
	t.Helper()
	e := &models.Expectation{
		Method:       strPtr("POST"),
		Path:         strPtr("^/hook$"),
		MockResponse: "ok",
		DelayMS:      delayMS,
		Times:        times,
	}
	require.NoError(t, store.AddExpectation(e))
	return e.ID.String()
}

func postHook(t *testing.T, base string) {
	t.Helper()
	resp, err := http.Post(base+"/hook", "text/plain", strings.NewReader(`{}`))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()
}

func TestServer_Wait_MultipleWaitersReleasedByOneMatch(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	const waiters = 3
	results := make([]<-chan waiterResult, waiters)
	for i := range results {
		ch, cancel := startWaiter(t, base, id, "wait=30s")
		t.Cleanup(cancel)
		results[i] = ch
	}
	require.Eventually(t, func() bool { return store.Waiting() == waiters }, 10*time.Second, 5*time.Millisecond)

	postHook(t, base)

	for _, ch := range results {
		r := awaitWaiter(t, ch, 10*time.Second)
		require.NoError(t, r.err)
		require.Equal(t, http.StatusOK, r.status)
		require.Equal(t, true, r.body["matched"])
		require.Equal(t, float64(1), r.body["matched_count"])
		require.NotContains(t, r.body, "timed_out")
		require.Empty(t, r.header.Get("X-Mock-Server"))
	}
}

func TestServer_Wait_HistoryReadableAsSoonAsWaitReturns(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	ch, cancel := startWaiter(t, base, id, "wait=30s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	postHook(t, base)

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)

	entries := store.GetHistory(false)
	require.Len(t, entries, 1)
	require.True(t, entries[0].MockMatched)
	require.Equal(t, id, entries[0].ExpectationID)
}

func TestServer_Wait_ReleasedBeforeDelay(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 5000, nil)

	matchCtx, cancelMatch := context.WithCancel(context.Background())
	t.Cleanup(cancelMatch)

	// The waiter blocks first, so the match below is what releases it.
	ch, cancel := startWaiter(t, base, id, "wait=30s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	matchDone := make(chan struct{})
	go func() {
		req, err := http.NewRequestWithContext(matchCtx, http.MethodPost, base+"/hook", strings.NewReader(`{}`))
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		close(matchDone)
	}()

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["matched"])

	// The delayed response has not completed: the waiter was released when the
	// request was received, before delay_ms fired.
	select {
	case <-matchDone:
		t.Fatal("waiter released only after the delayed response completed")
	default:
	}
}

func TestServer_Wait_Timeout(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	// One match, but the wait asks for two: it ends at the deadline.
	postHook(t, base)

	ch, cancel := startWaiter(t, base, id, "wait=200ms&count=2")
	t.Cleanup(cancel)

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["timed_out"])
	require.Equal(t, true, r.body["matched"]) // matched keeps its meaning
	require.Equal(t, float64(1), r.body["matched_count"])
	require.Equal(t, "timed-out", r.header.Get("X-Mock-Server"))
}

func TestServer_Wait_AlreadySatisfiedReturnsAtOnce(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	postHook(t, base)

	start := time.Now()
	ch, cancel := startWaiter(t, base, id, "wait=30s&count=1")
	t.Cleanup(cancel)

	r := awaitWaiter(t, ch, 5*time.Second)
	require.NoError(t, r.err)
	require.Less(t, time.Since(start), 5*time.Second)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["matched"])
	require.NotContains(t, r.body, "timed_out")
	require.Empty(t, r.header.Get("X-Mock-Server"))
}

func TestServer_Wait_NoWaitAnswersImmediately(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	// No wait and wait=0 both answer at once, as before.
	for _, query := range []string{"", "wait=0"} {
		w := do(srv, http.MethodGet, "/api/expectation/"+id+"?"+query, "")
		require.Equal(t, http.StatusOK, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, false, body["matched"])
		require.Equal(t, float64(0), body["matched_count"])
		require.NotContains(t, body, "timed_out")
	}

	postHook(t, base)
	w := do(srv, http.MethodGet, "/api/expectation/"+id, "")
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, true, body["matched"])
	require.Equal(t, float64(1), body["matched_count"])
	require.NotContains(t, body, "timed_out")
}

func TestServer_CheckExpectation_WaitValidation(t *testing.T) {
	srv, store := newTestServer(t)
	id := addWaitExp(t, store, 0, new(2))

	tests := []struct {
		name         string
		query        string
		wantContains string
	}{
		{"wait over 60s", "wait=61s", "at most"},
		{"wait negative", "wait=-5s", "negative"},
		{"wait unparseable", "wait=abc", "10s"},
		{"wait bare number is not seconds", "wait=10", "10s"},
		{"count below 1", "wait=1s&count=0", "count"},
		{"count not an integer", "wait=1s&count=1.5", "count"},
		{"count without wait", "count=2", "count"},
		{"count with wait=0", "wait=0&count=2", "count"},
		{"count above times", "wait=1s&count=3", "times"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := do(srv, http.MethodGet, "/api/expectation/"+id+"?"+tc.query, "")
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), tc.wantContains)
		})
	}

	t.Run("nil times has no cap", func(t *testing.T) {
		id2 := addWaitExp(t, store, 0, nil)
		w := do(srv, http.MethodGet, "/api/expectation/"+id2+"?wait=1ms&count=1000", "")
		require.Equal(t, http.StatusOK, w.Code) // unreachable count, but no 400 cap
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, true, body["timed_out"])
	})
}

func TestServer_Wait_RemovedClearedReplacedGive404(t *testing.T) {
	t.Run("removed", func(t *testing.T) {
		srv, store := newTestServer(t)
		base := newWaitServer(t, srv)
		id := addWaitExp(t, store, 0, nil)

		ch, cancel := startWaiter(t, base, id, "wait=30s")
		t.Cleanup(cancel)
		require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

		require.Equal(t, http.StatusNoContent, do(srv, http.MethodDelete, "/api/expectation/"+id, "").Code)

		r := awaitWaiter(t, ch, 5*time.Second)
		require.NoError(t, r.err)
		require.Equal(t, http.StatusNotFound, r.status)
	})

	t.Run("cleared", func(t *testing.T) {
		srv, store := newTestServer(t)
		base := newWaitServer(t, srv)
		id := addWaitExp(t, store, 0, nil)

		ch, cancel := startWaiter(t, base, id, "wait=30s")
		t.Cleanup(cancel)
		require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

		require.Equal(t, http.StatusNoContent, do(srv, http.MethodDelete, "/api/expectations", "").Code)

		r := awaitWaiter(t, ch, 5*time.Second)
		require.NoError(t, r.err)
		require.Equal(t, http.StatusNotFound, r.status)
	})

	t.Run("replaced", func(t *testing.T) {
		srv, store := newTestServer(t)
		base := newWaitServer(t, srv)
		id := addWaitExp(t, store, 0, nil)

		ch, cancel := startWaiter(t, base, id, "wait=30s")
		t.Cleanup(cancel)
		require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

		w := do(srv, http.MethodPut, "/api/expectations", `[{"method":"POST","path":"^/hook$","mock":"ok"}]`)
		require.Equal(t, http.StatusOK, w.Code)

		r := awaitWaiter(t, ch, 5*time.Second)
		require.NoError(t, r.err)
		require.Equal(t, http.StatusNotFound, r.status)
	})
}

func TestServer_Wait_UpdateKeepsWaiting(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, new(5))

	ch, cancel := startWaiter(t, base, id, "wait=30s&count=2")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	upd := do(srv, http.MethodPut, "/api/expectation/"+id, `{"method":"POST","path":"^/hook$","mock":"updated","times":5}`)
	require.Equal(t, http.StatusOK, upd.Code)

	// The update neither releases the waiter nor loses the match count.
	require.Equal(t, 1, store.Waiting())

	postHook(t, base) // count 1 of 2: still waiting
	postHook(t, base)

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["matched"])
	require.Equal(t, float64(2), r.body["matched_count"])
	require.NotContains(t, r.body, "timed_out")
}

func TestServer_Wait_UpdateLoweringTimesRunsToDeadline(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, new(5))

	ch, cancel := startWaiter(t, base, id, "wait=300ms&count=3")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	// Lower times below the requested count: the wait must run to its deadline.
	upd := do(srv, http.MethodPut, "/api/expectation/"+id, `{"method":"POST","path":"^/hook$","mock":"ok","times":1}`)
	require.Equal(t, http.StatusOK, upd.Code)

	postHook(t, base) // times=1 allows one match, but count=3 stays unreachable

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["timed_out"])
	require.Equal(t, float64(1), r.body["matched_count"])
}

func TestServer_Wait_MaxWaiters(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	const blocked = 64
	results := make([]<-chan waiterResult, blocked)
	for i := range results {
		ch, cancel := startWaiter(t, base, id, "wait=60s")
		t.Cleanup(cancel)
		results[i] = ch
	}
	require.Eventually(t, func() bool { return store.Waiting() == blocked }, 30*time.Second, 5*time.Millisecond)

	// The next waiter that would block gets 503.
	ch65, cancel65 := startWaiter(t, base, id, "wait=60s")
	t.Cleanup(cancel65)
	r := awaitWaiter(t, ch65, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusServiceUnavailable, r.status)

	// A request that can answer at once is neither counted nor refused.
	w := do(srv, http.MethodGet, "/api/expectation/"+id, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, blocked, store.Waiting())
}

func TestServer_Wait_DisconnectFreesSlot(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	ch1, cancel1 := startWaiter(t, base, id, "wait=60s")
	t.Cleanup(cancel1)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	cancel1() // the caller disconnects
	r := awaitWaiter(t, ch1, 5*time.Second)
	require.Error(t, r.err)

	require.Eventually(t, func() bool { return store.Waiting() == 0 }, 5*time.Second, 5*time.Millisecond)

	// The freed slot lets a new waiter block.
	_, cancel2 := startWaiter(t, base, id, "wait=60s")
	t.Cleanup(cancel2)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 5*time.Second, 5*time.Millisecond)
}

func TestServer_Wait_ShutdownAnswersPendingWait(t *testing.T) {
	srv, store := newTestServer(t)
	base := newWaitServer(t, srv)
	id := addWaitExp(t, store, 0, nil)

	ch, cancel := startWaiter(t, base, id, "wait=60s")
	t.Cleanup(cancel)
	require.Eventually(t, func() bool { return store.Waiting() == 1 }, 10*time.Second, 5*time.Millisecond)

	// Shutdown releases the pending wait, which is answered at once.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	require.NoError(t, srv.Stop(shutdownCtx))

	r := awaitWaiter(t, ch, 10*time.Second)
	require.NoError(t, r.err)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, true, r.body["timed_out"])
	require.Equal(t, "timed-out", r.header.Get("X-Mock-Server"))

	// A second Stop must not panic on the already-closed shutdown channel.
	require.NotPanics(t, func() { _ = srv.Stop(shutdownCtx) })
}
