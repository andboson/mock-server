package server

import (
	"net/http"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"

	"github.com/stretchr/testify/require"
)

func TestServer_CORS_DefaultPermissive(t *testing.T) {
	srv, _ := newTestServer(t)

	w := do(srv, http.MethodGet, "/api/history", "")
	require.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "GET, POST, PUT, PATCH, DELETE, OPTIONS", w.Header().Get("Access-Control-Allow-Methods"))
	require.Equal(t, "Content-Type", w.Header().Get("Access-Control-Allow-Headers"))
}

func TestServer_CORS_EnvOverride(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.SetCORSAllowOrigin("https://dash.example")

	w := do(srv, http.MethodGet, "/api/history", "")
	require.Equal(t, "https://dash.example", w.Header().Get("Access-Control-Allow-Origin"))
}

func TestServer_CORS_Preflight(t *testing.T) {
	srv, store := newTestServer(t)
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method: strPtr("POST"), Path: strPtr("^/thing$"), MockResponse: "ok",
	}))

	w := do(srv, http.MethodOptions, "/api/expectation", "")
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "GET, POST, PUT, PATCH, DELETE, OPTIONS", w.Header().Get("Access-Control-Allow-Methods"))
	require.Equal(t, "Content-Type", w.Header().Get("Access-Control-Allow-Headers"))

	w = do(srv, http.MethodOptions, "/api/nope", "")
	require.Equal(t, http.StatusNoContent, w.Code, "preflight answers even for unregistered /api/* paths")

	require.Empty(t, store.GetHistory(false), "preflight is never recorded")

	// mock routes keep their behavior: OPTIONS on a non-/api/ path is an unmatched mock request
	w = do(srv, http.MethodOptions, "/thing", "")
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "CORS headers stay off mock routes")
	require.Len(t, store.GetHistory(false), 1, "only the mock OPTIONS is recorded")
}
