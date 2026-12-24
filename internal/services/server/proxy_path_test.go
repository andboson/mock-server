package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// pathUpstream records the request URI of every request it gets. It is a bare
// handler: a mux would clean the path before the test saw it.
func pathUpstream(t *testing.T) (string, *[]string) {
	t.Helper()
	var got []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.RequestURI)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	return upstream.URL, &got
}

func TestServer_Proxy_EscapedPaths(t *testing.T) {
	const (
		saved    = iota // forwarded once, then replayed
		notSaved        // forwarded every time
		refused         // 502, the upstream is not called
	)

	tests := []struct {
		path string
		want int
	}{
		{"/100%25", saved},
		{"/a%252Fb", saved},
		{"/a%3Fb", saved},
		{"/a%23b", saved},
		{"/a%20b", saved},
		{"/a%41b", saved},
		{"/caf%c3%a9", saved},
		{"/Orders(1)", saved},
		{"/a/%2e%2e/b", saved},
		{"/a/%2E/b", saved},
		{"/a/", saved},
		{"/a%20b/", saved},
		{"/a|b", saved},
		{"/café%20menu", saved},
		{"/a%2Fb", notSaved},
		{"/a%2fb", notSaved},
		{"/a%2F", notSaved},
		{"/a/..%2Fb", notSaved},
		{"/a%2F%2E%2E/b", notSaved},
		{"/a%3Bb", notSaved},
		{"/a%40b", notSaved},
		{"/a%28b%29", notSaved},
		{"/a|b%2Fc", refused},
		{"/café%2f", refused},
		{`/a"b%40c`, refused},
		{"/a|(b)", refused},
	}

	// The keys are the path of PROXY_TARGET, the values what it puts in front of the forwarded path.
	bases := map[string]string{"": "", "/base": "/base", "/base/": "/base", "/b%2Fc%20d": "/b%2Fc%20d"}

	// What the client wrote is escaped on the way out only where HTTP needs it.
	wire := map[string]string{"/a|b": "/a%7Cb", "/café%20menu": "/caf%C3%A9%20menu"}

	for base, prefix := range bases {
		for _, tt := range tests {
			t.Run(base+" "+tt.path, func(t *testing.T) {
				url, got := pathUpstream(t)
				srv, store := newProxyTestServer(t, url+base)

				w := do(srv, http.MethodGet, tt.path+"?q=%2F", "")
				if tt.want == refused {
					require.Equal(t, http.StatusBadGateway, w.Code)
					require.Equal(t, "mock-server: proxy cannot forward this path unchanged\n", w.Body.String())
					require.Empty(t, *got)
					require.Empty(t, store.DumpAvailableExpectations())

					return
				}

				sent := tt.path
				if s, ok := wire[sent]; ok {
					sent = s
				}
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(t, []string{prefix + sent + "?q=%2F"}, *got)

				w = do(srv, http.MethodGet, tt.path+"?q=%2F", "")
				require.Equal(t, http.StatusOK, w.Code)
				if tt.want == saved {
					require.Len(t, *got, 1)
					require.Len(t, store.DumpAvailableExpectations(), 1)
				} else {
					require.Len(t, *got, 2)
					require.Empty(t, store.DumpAvailableExpectations())
				}
			})
		}
	}
}

func TestServer_Proxy_EscapedSlashDoesNotAnswerSlash(t *testing.T) {
	url, got := pathUpstream(t)
	srv, _ := newProxyTestServer(t, url)

	do(srv, http.MethodGet, "/a%2Fb", "")
	do(srv, http.MethodGet, "/a/b", "")

	require.Equal(t, []string{"/a%2Fb", "/a/b"}, *got)
}

// A literal dot segment never reaches the proxy: ServeMux redirects it.
func TestServer_Proxy_LiteralDotSegmentsAreRedirected(t *testing.T) {
	url, got := pathUpstream(t)
	srv, _ := newProxyTestServer(t, url+"/base")

	w := do(srv, http.MethodGet, "/a/../b", "")

	require.Equal(t, http.StatusTemporaryRedirect, w.Code)
	require.Equal(t, "/b", w.Header().Get("Location"))
	require.Empty(t, *got)
}
