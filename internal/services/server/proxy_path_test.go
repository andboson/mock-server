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
	)

	tests := []struct {
		path string
		want int
	}{
		{"/a!'*,;[]b", saved},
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
		{"/users/a%40b.com", saved},
		{"/a%3Bb", saved},
		{"/a%28b%29", saved},
		{"/a|(b)", saved},
		{"/café(1)", saved},
		{"/a|(b%29", saved},
		{`/a"b%40c`, saved},
		{"/a{b}^`<c>\\", saved},
		{"/a#b", saved},
		{"/a%2Fb", notSaved},
		{"/a%2fb", notSaved},
		{"/a%2F", notSaved},
		{"/a/..%2Fb", notSaved},
		{"/a%2F%2E%2E/b", notSaved},
		{"/a|b%2Fc", notSaved},
		{"/café%2f", notSaved},
		{"/a\xff", notSaved},
	}

	// The keys are the path of PROXY_TARGET, the values what it puts in front of the forwarded path.
	bases := map[string]string{"": "", "/base": "/base", "/base/": "/base", "/b%2Fc%20d": "/b%2Fc%20d"}

	// Only what a URL cannot carry is percent-encoded on the way out.
	wire := map[string]string{
		"/a|b":         "/a%7Cb",
		"/café%20menu": "/caf%C3%A9%20menu",
		"/a|(b)":       "/a%7C(b)",
		"/café(1)":     "/caf%C3%A9(1)",
		"/a|(b%29":     "/a%7C(b%29",
		`/a"b%40c`:     "/a%22b%40c",
		"/a{b}^`<c>\\": "/a%7Bb%7D%5E%60%3Cc%3E%5C",
		"/a#b":         "/a%23b",
		"/a|b%2Fc":     "/a%7Cb%2Fc",
		"/café%2f":     "/caf%C3%A9%2f",
		"/a\xff":       "/a%FF",
	}

	for base, prefix := range bases {
		for _, tt := range tests {
			t.Run(base+" "+tt.path, func(t *testing.T) {
				url, got := pathUpstream(t)
				srv, store := newProxyTestServer(t, url+base)

				w := do(srv, http.MethodGet, tt.path+"?q=%2F", "")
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

	for _, path := range []string{"/a%2Fb", "/a/b", "/café%2Fx", "/café/x"} {
		do(srv, http.MethodGet, path, "")
	}

	require.Equal(t, []string{"/a%2Fb", "/a/b", "/caf%C3%A9%2Fx", "/caf%C3%A9/x"}, *got)
}

// ServeMux does not clean the path of a CONNECT request, so joining it to the target would.
func TestServer_Proxy_PathThatJoiningWouldChangeIsRefused(t *testing.T) {
	url, got := pathUpstream(t)
	srv, store := newProxyTestServer(t, url+"/base")

	w := do(srv, http.MethodConnect, "/a/../b", "")

	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Equal(t, "mock-server: proxy cannot forward this path unchanged\n", w.Body.String())
	require.Empty(t, *got)
	require.Empty(t, store.DumpAvailableExpectations())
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
