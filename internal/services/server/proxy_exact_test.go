package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// newEchoUpstream answers every request with its method, URI and body, and counts the requests.
func newEchoUpstream(t *testing.T) (string, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(r.Method + " " + r.URL.RequestURI() + " " + string(body)))
	}))
	t.Cleanup(ts.Close)

	return ts.URL, &hits
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, err := zw.Write(data)
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	return buf.Bytes()
}

func Test_serveProxy_recordingAnswersOnlyItsRequest(t *testing.T) {
	type request struct{ method, uri, body string }

	tests := []struct {
		name            string
		recorded, other request
	}{
		{"longer path", request{"GET", "/users", ""}, request{"GET", "/users/1", ""}},
		{"regex character in the path", request{"GET", "/a.b", ""}, request{"GET", "/aXb", ""}},
		{"longer query value", request{"GET", "/p?page=1", ""}, request{"GET", "/p?page=10", ""}},
		{"query after no query", request{"GET", "/l", ""}, request{"GET", "/l?page=2", ""}},
		{"no query after query", request{"GET", "/l?page=2", ""}, request{"GET", "/l", ""}},
		{"malformed query after no query", request{"GET", "/l", ""}, request{"GET", "/l?q=100%", ""}},
		{"no query after malformed query", request{"GET", "/l?q=100%", ""}, request{"GET", "/l", ""}},
		{"other malformed query", request{"GET", "/l?a=1;b=2", ""}, request{"GET", "/l?a=3;b=4", ""}},
		{"non-GET query", request{"DELETE", "/d?id=1", ""}, request{"DELETE", "/d?id=2", ""}},
		{"body after no body", request{"POST", "/e", ""}, request{"POST", "/e", "hello"}},
		{"longer text body", request{"POST", "/t", "a.b"}, request{"POST", "/t", "a.b.c"}},
		{"extra JSON field", request{"POST", "/j", `{"c":"usd"}`}, request{"POST", "/j", `{"c":"usd","coupon":"x"}`}},
		{"body of a GET", request{"GET", "/s", `{"q":1}`}, request{"GET", "/s", `{"q":2}`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, hits := newEchoUpstream(t)
			srv, _ := newProxyTestServer(t, url)

			for _, r := range []request{tt.recorded, tt.other} {
				w := do(srv, r.method, r.uri, r.body)
				require.Equal(t, r.method+" "+r.uri+" "+r.body, w.Body.String())
			}
			require.Equal(t, int32(2), hits.Load())
		})
	}
}

func Test_serveProxy_repeatedRequestIsReplayed(t *testing.T) {
	tests := []struct{ name, method, uri, repeat, body string }{
		{"no query", "GET", "/users", "/users", ""},
		{"reordered query", "GET", "/p?a=1&b=x.y", "/p?b=x.y&a=1", ""},
		{"malformed query", "GET", "/l?q=100%", "/l?q=100%", ""},
		{"no body", "POST", "/e", "/e", ""},
		{"JSON body", "POST", "/j", "/j", `{"c":"usd","list":[1,2]}`},
		{"multi-line body", "POST", "/t", "/t", "a.b\n(c)*\n"},
		{"largest body", "POST", "/t", "/t", strings.Repeat("x", maxRecordedBodyBytes)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, hits := newEchoUpstream(t)
			srv, _ := newProxyTestServer(t, url)

			first := do(srv, tt.method, tt.uri, tt.body)
			second := do(srv, tt.method, tt.repeat, tt.body)

			require.Equal(t, first.Body.String(), second.Body.String())
			require.Equal(t, int32(1), hits.Load())
		})
	}
}

func Test_serveProxy_unrepeatableRequestIsNotSaved(t *testing.T) {
	tests := []struct{ name, method, uri, body string }{
		{"non-GET with a query", "POST", "/pay?dry=1", "x"},
		{"GET with a body", "GET", "/search", `{"q":1}`},
		{"large body", "POST", "/upload", strings.Repeat("x", maxRecordedBodyBytes+1)},
		// a regex reads an invalid byte as U+FFFD, so a recording of one would answer the other
		{"U+FFFD in the body", "POST", "/x", "a\uFFFD"},
		{"U+FFFD in the path", "POST", "/%EF%BF%BD", "a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, hits := newEchoUpstream(t)
			srv, store := newProxyTestServer(t, url)

			for range 2 {
				w := do(srv, tt.method, tt.uri, tt.body)
				require.Equal(t, tt.method+" "+tt.uri+" "+tt.body, w.Body.String())
			}

			require.Equal(t, int32(2), hits.Load())
			require.Empty(t, store.DumpAvailableExpectations())

			history := store.GetHistory(false)
			require.Len(t, history, 2)
			require.False(t, history[0].MockMatched)
		})
	}
}

func Test_serveProxy_binaryRequestIsNotLogged(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	srv, store := newProxyTestServer(t, upstream.URL)
	do(srv, http.MethodPost, "/upload", "\xffsecret")
	do(srv, http.MethodGet, "/q?a=%&b=\xffsecret", "")

	require.Empty(t, store.DumpAvailableExpectations())
	require.Contains(t, logged.String(), "not saved")
	require.Contains(t, logged.String(), "is not text")
	require.NotContains(t, logged.String(), "secret")
}

func Test_serveProxy_headWithGzipIsReplayed(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Encoding", "gzip")
	}))
	defer upstream.Close()

	srv, _ := newProxyTestServer(t, upstream.URL)
	for range 2 {
		require.Equal(t, http.StatusOK, do(srv, http.MethodHead, "/h", "").Code)
	}
	require.Equal(t, int32(1), hits.Load())
}

func Test_serveProxy_gzipSurvivesExportAndReload(t *testing.T) {
	const plain = `{"hello":"world"}`

	packed := gzipped(t, []byte(plain))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(packed)
	}))
	defer upstream.Close()

	srv, _ := newProxyTestServer(t, upstream.URL)
	handler := srv.server.Handler
	send := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		return w
	}
	acceptGzip := map[string]string{"Accept-Encoding": "gzip"}

	live := send(http.MethodGet, "/g", "", acceptGzip)
	require.Equal(t, "gzip", live.Header().Get("Content-Encoding"))
	require.Equal(t, packed, live.Body.Bytes())

	exported := send(http.MethodGet, "/api/expectations", "", nil).Body.String()
	require.Equal(t, http.StatusOK, send(http.MethodPut, "/api/expectations", exported, nil).Code)
	upstream.Close() // from here on only the recording can answer

	for _, headers := range []map[string]string{acceptGzip, nil} {
		w := send(http.MethodGet, "/g", "", headers)
		require.Equal(t, http.StatusOK, w.Code)
		require.Empty(t, w.Header().Get("Content-Encoding"))
		require.Equal(t, plain, w.Body.String())
	}
}

func Test_serveProxy_unstorableResponseIsNotSaved(t *testing.T) {
	tests := []struct {
		name, encoding string
		body           []byte
	}{
		{"binary body", "", []byte{0x89, 'P', 'N', 'G', 0xff, 0xfe}},
		{"unsupported encoding", "br", []byte("not really brotli")},
		{"broken gzip", "gzip", []byte("not gzip")},
		{"truncated gzip", "gzip", gzipped(t, []byte("cut off before the end"))[:20]},
		{"gzip that decodes over the limit", "gzip", gzipped(t, make([]byte, maxRequestBodyBytes+1))},
		{"file reference", "", []byte("@/etc/hostname")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				if tt.encoding != "" {
					w.Header().Set("Content-Encoding", tt.encoding)
				}
				_, _ = w.Write(tt.body)
			}))
			defer upstream.Close()

			srv, store := newProxyTestServer(t, upstream.URL)

			for range 2 {
				w := doWithHeaders(t, srv, http.MethodGet, "/img", "", map[string]string{"Accept-Encoding": "gzip, br"})
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(t, tt.encoding, w.Header().Get("Content-Encoding"))
				require.Equal(t, tt.body, w.Body.Bytes())
			}

			require.Equal(t, int32(2), hits.Load())
			require.Empty(t, store.DumpAvailableExpectations())
			require.False(t, store.GetHistory(false)[0].MockMatched)
		})
	}
}

func Test_serveProxy_nonTextHeaderIsNotSaved(t *testing.T) {
	const latin1 = "attachment; filename=\"caf\xe9.txt\""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", latin1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)
	w := do(srv, http.MethodGet, "/file", "")

	require.Equal(t, latin1, w.Header().Get("Content-Disposition"))
	require.Empty(t, store.DumpAvailableExpectations()) // a JSON export would replace the byte
}

func Test_serveProxy_largestGzipResponseIsSaved(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(gzipped(t, bytes.Repeat([]byte("x"), maxRequestBodyBytes)))
	}))
	defer upstream.Close()

	srv, store := newProxyTestServer(t, upstream.URL)
	doWithHeaders(t, srv, http.MethodGet, "/big", "", map[string]string{"Accept-Encoding": "gzip"})

	saved := store.DumpAvailableExpectations()
	require.Len(t, saved, 1)
	require.Len(t, saved[0].MockResponse, maxRequestBodyBytes)
}
