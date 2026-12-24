package server

import (
	"net/http"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"

	"github.com/stretchr/testify/require"
)

func TestServer_Healthz(t *testing.T) {
	srv, store := newTestServer(t)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		w := do(srv, method, "/healthz", "")
		require.Equal(t, http.StatusOK, w.Code, method)
	}
	require.Empty(t, store.GetHistory(false), "healthz probes are never recorded")
}

func TestServer_ProbeTraffic_NotRecorded(t *testing.T) {
	srv, store := newTestServer(t)

	w := do(srv, http.MethodGet, "/healthz", "")
	require.Equal(t, http.StatusOK, w.Code)

	w = do(srv, http.MethodGet, "/openapi.yaml", "")
	require.Equal(t, http.StatusOK, w.Code)

	w = do(srv, http.MethodGet, "/api/nope", "")
	require.Equal(t, http.StatusNotFound, w.Code, "unregistered /api/* keeps its response")
	require.Equal(t, "unmatched", w.Header().Get("X-Mock-Server"))

	require.Empty(t, store.GetHistory(false), "probe traffic is recorded in neither history nor dashboard")
}

func TestServer_SimilarPaths_StillRecorded(t *testing.T) {
	srv, store := newTestServer(t)
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method: strPtr("GET"), Path: strPtr("^/healthzfoo$"), MockResponse: "ok",
	}))

	do(srv, http.MethodGet, "/healthzfoo", "") // matches an expectation
	do(srv, http.MethodGet, "/apixyz", "")     // unmatched, still recorded

	history := store.GetHistory(false)
	require.Len(t, history, 2)
	require.True(t, history[0].MockMatched)
	require.False(t, history[1].MockMatched)
}
