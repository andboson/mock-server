package server

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/require"
)

func newProxyTestServer(t *testing.T, target string) (*Server, *expectations.Store) {
	t.Helper()
	srv, store := newTestServer(t)
	srv.SetProxyTarget(target)
	return srv, store
}

func doWithHeaders(t *testing.T, srv *Server, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, req)

	return w
}

func TestServer_Proxy_OffByDefault(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	_ = upstream

	srv, _ := newTestServer(t) // no proxy target set
	w := do(srv, http.MethodGet, "/v1/charges", "")
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "unmatched", w.Header().Get("X-Mock-Server"))
	require.Zero(t, hits.Load())
}

func TestServer_Proxy_ForwardSaveReplay(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		require.Equal(t, "/v1/charges", r.URL.Path)
		if hits.Load() == 1 {
			require.Equal(t, "Bearer x", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"ch_1"}`))
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)

	w := doWithHeaders(t, srv, http.MethodPost, "/v1/charges", `{"amount":100}`, map[string]string{"Authorization": "Bearer x"})
	require.Equal(t, http.StatusCreated, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.Equal(t, `{"id":"ch_1"}`, w.Body.String())
	require.Equal(t, int32(1), hits.Load())

	// A saved expectation exists covering method+path+body.
	dump := store.DumpAvailableExpectations()
	require.Len(t, dump, 1)
	require.NotNil(t, dump[0].Method)
	require.Equal(t, "POST", *dump[0].Method)
	require.NotNil(t, dump[0].Path)
	require.Equal(t, "^/v1/charges$", *dump[0].Path)
	require.Nil(t, dump[0].RequestJSON)
	require.Equal(t, `^\{"amount":100\}$`, *dump[0].Request)
	require.Equal(t, http.StatusCreated, dump[0].StatusCode)
	require.Equal(t, `{"id":"ch_1"}`, dump[0].MockResponse)

	// Replay: same request matches the saved expectation, upstream is not hit again.
	w = doWithHeaders(t, srv, http.MethodPost, "/v1/charges", `{"amount":100}`, map[string]string{"Authorization": "Bearer x"})
	require.Equal(t, http.StatusCreated, w.Code)
	require.Equal(t, `{"id":"ch_1"}`, w.Body.String())
	require.Equal(t, int32(1), hits.Load())

	// A different body does not match: it is forwarded again.
	w = doWithHeaders(t, srv, http.MethodPost, "/v1/charges", `{"amount":200}`, nil)
	require.Equal(t, http.StatusCreated, w.Code)
	require.Equal(t, int32(2), hits.Load())
}

func TestServer_Proxy_ExactBodyMatch(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("plain"))
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)

	do(srv, http.MethodPost, "/v1/legacy", "raw-body")

	dump := store.DumpAvailableExpectations()
	require.Len(t, dump, 1)
	require.Nil(t, dump[0].RequestJSON, "non-JSON body is not saved as request_json")
	require.NotNil(t, dump[0].Request)
	require.Equal(t, "^raw-body$", *dump[0].Request)
}

func TestServer_Proxy_HeaderRedaction(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Authorization", "Bearer secret")
		w.Header().Set("Set-Cookie", "id=xyz")
		w.Header().Set("Proxy-Authorization", "Basic secret")
		w.Header().Set("X-Api-Key", "key-123")
		w.Header().Set("X-Custom", "keep-me")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)
	do(srv, http.MethodGet, "/v1/whoami", "")

	dump := store.DumpAvailableExpectations()
	require.Len(t, dump, 1)
	hdrs := dump[0].ResponseHeaders
	require.Equal(t, "[REDACTED]", hdrs["Authorization"])
	require.Equal(t, "[REDACTED]", hdrs["Set-Cookie"])
	require.Equal(t, "[REDACTED]", hdrs["Proxy-Authorization"])
	require.Equal(t, "[REDACTED]", hdrs["X-Api-Key"])
	require.Equal(t, "keep-me", hdrs["X-Custom"])
	require.NotContains(t, hdrs, "Content-Length")
	require.NotContains(t, hdrs, "Connection")
}

func TestSavedHeaders_RedactsAllNames(t *testing.T) {
	// Go's transport drops request-only headers (Cookie) from responses, so
	// the full redaction list is covered here directly.
	h := http.Header{}
	for _, name := range []string{"Authorization", "Cookie", "Set-Cookie", "Proxy-Authorization", "X-Api-Key"} {
		h.Add(name, "secret")
	}
	h.Add("Connection", "keep-alive")
	h.Add("Content-Length", "42")
	h.Add("X-Keep", "fine")

	out := savedHeaders(h)
	for _, name := range []string{"Authorization", "Cookie", "Set-Cookie", "Proxy-Authorization", "X-Api-Key"} {
		require.Equal(t, "[REDACTED]", out[name], name)
	}
	require.NotContains(t, out, "Connection")
	require.NotContains(t, out, "Content-Length")
	require.Equal(t, "fine", out["X-Keep"])

	// Non-canonical names (not http.Header keys) still redact and drop: the
	// helper does not rely on http.Header canonicalization.
	weird := savedHeaders(http.Header{"authorization": {"secret"}, "connection": {"keep-alive"}, "x-custom": {"fine"}})
	require.Equal(t, "[REDACTED]", weird["authorization"])
	require.NotContains(t, weird, "connection")
	require.Equal(t, "fine", weird["x-custom"])
}

func TestServer_Proxy_ApiPathsNotProxied(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer upstream.Close()

	srv, _ := newProxyTestServer(t, upstream.URL)

	w := do(srv, http.MethodGet, "/api/whatever", "")
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "unmatched", w.Header().Get("X-Mock-Server"))
	require.Zero(t, hits.Load(), "/api/ paths are never proxied")
}

func TestServer_Proxy_UpstreamError(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target := dead.URL
	dead.Close() // target is now unreachable

	srv, store := newProxyTestServer(t, target)

	w := do(srv, http.MethodGet, "/v1/charges", "")
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Empty(t, store.DumpAvailableExpectations(), "nothing is saved on upstream error")

	history := store.GetHistory(false)
	require.Len(t, history, 1)
	require.False(t, history[0].MockMatched, "history entry stays unmatched")
}

func TestServer_Proxy_OverCapStreamedNotSaved(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), maxRequestBodyBytes+1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)
	w := do(srv, http.MethodGet, "/v1/charges", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, w.Body.Bytes(), len(payload), "the full response streams beyond the cap")
	require.Empty(t, store.DumpAvailableExpectations(), "responses beyond the cap are not saved")

	history := store.GetHistory(false)
	require.Len(t, history, 1)
	require.False(t, history[0].MockMatched, "history stays unmatched")
}

func TestServer_Proxy_RedirectsNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer target.Close()

	srv, _ := newProxyTestServer(t, target.URL)

	w := do(srv, http.MethodGet, "/v1/charges", "")
	require.Equal(t, http.StatusFound, w.Code, "the 3xx is returned as-is, not followed")
	require.Equal(t, "/elsewhere", w.Header().Get("Location"))
}

func TestServer_Proxy_MatchedHistoryRecorded(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)
	do(srv, http.MethodGet, "/v1/charges", "")

	dump := store.DumpAvailableExpectations()
	require.Len(t, dump, 1)

	history := store.GetHistory(false)
	require.Len(t, history, 1)
	require.True(t, history[0].MockMatched)
	require.Equal(t, dump[0].ID.String(), history[0].ExpectationID)
	require.Equal(t, "ok", history[0].BodyMock)

	count, err := store.MatchedCount(dump[0].ID.String())
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestServer_Proxy_PartialAndNotModifiedNotSaved(t *testing.T) {
	for _, tc := range []struct {
		header, value string
		status        int
		body          string
	}{
		{"Range", "bytes=0-3", http.StatusPartialContent, "full"},
		{"If-None-Match", `"v1"`, http.StatusNotModified, ""},
	} {
		t.Run(tc.header, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(tc.header) == tc.value {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte("full response"))
			}))
			defer upstream.Close()

			srv, store := newProxyTestServer(t, upstream.URL)
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			w := doWithHeaders(t, srv, http.MethodGet, "/file", "", map[string]string{tc.header: tc.value})
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.body, w.Body.String())
			require.Empty(t, store.DumpAvailableExpectations())
			require.Contains(t, logs.String(), fmt.Sprintf("not saved: not recordable: a %d response", tc.status))

			w = do(srv, http.MethodGet, "/file", "")
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, "full response", w.Body.String())
		})
	}
}

func TestServer_Proxy_ErrorStatusIsStillSaved(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)

	w := do(srv, http.MethodGet, "/missing", "")
	require.Equal(t, http.StatusNotFound, w.Code)

	saved := store.DumpAvailableExpectations()
	require.Len(t, saved, 1)
	require.Equal(t, http.StatusNotFound, saved[0].StatusCode)
}
