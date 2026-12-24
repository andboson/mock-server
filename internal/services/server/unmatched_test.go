package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServer_Unmatched_HeaderAndBody(t *testing.T) {
	srv := &Server{store: expectations.NewStore()}
	rr := httptest.NewRecorder()

	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("x")))

	assert.Equal(t, http.StatusNotFound, rr.Code)
	assert.Equal(t, "unmatched", rr.Header().Get("X-Mock-Server"))
	assert.Contains(t, rr.Header().Get("Content-Type"), "text/plain")
	assert.Equal(t, "mock-server: no expectation matched POST /v1/charges\n", rr.Body.String())
	assert.Len(t, srv.store.GetHistory(false), 1, "unmatched request is still recorded")
}

func nearMissStore(t *testing.T, n int) *expectations.Store {
	t.Helper()
	store := expectations.NewStore()
	for range n {
		require.NoError(t, store.AddExpectation(&models.Expectation{
			Method: strPtr("POST"), Path: strPtr("/v1/charges"), Request: strPtr("secret-regex-.*"), StatusCode: 200,
		}))
	}
	// different path: not a near miss
	require.NoError(t, store.AddExpectation(&models.Expectation{Method: strPtr("POST"), Path: strPtr("/other"), Request: strPtr("a")}))

	return store
}

func TestServer_Unmatched_NearMisses(t *testing.T) {
	store := nearMissStore(t, 2)
	srv := &Server{store: store}
	rr := httptest.NewRecorder()

	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("nope")))

	body := rr.Body.String()
	assert.Contains(t, body, "near misses")
	for _, e := range store.DumpAvailableExpectations()[:2] {
		assert.Contains(t, body, e.ID.String())
	}
	assert.Equal(t, 2, strings.Count(body, "\n- "))
	assert.NotContains(t, body, "secret-regex")
}

func TestServer_Unmatched_NearMissesCappedAtFive(t *testing.T) {
	srv := &Server{store: nearMissStore(t, 8)}
	rr := httptest.NewRecorder()

	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("nope")))

	assert.Equal(t, 5, strings.Count(rr.Body.String(), "\n- "))
}

func TestServer_Unmatched_NoNearMissSection(t *testing.T) {
	srv := &Server{store: nearMissStore(t, 0)}
	rr := httptest.NewRecorder()

	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("nope")))

	assert.NotContains(t, rr.Body.String(), "near misses")
}

func TestServer_Unmatched_NearMissNames(t *testing.T) {
	store := expectations.NewStore()
	named := &models.Expectation{Method: strPtr("POST"), Path: strPtr("/v1/charges"), Request: strPtr("secret-.*"), StatusCode: 200, Name: "charge-declined"}
	require.NoError(t, store.AddExpectation(named))
	unnamed := &models.Expectation{Method: strPtr("POST"), Path: strPtr("/v1/charges"), Request: strPtr("other-.*"), StatusCode: 200}
	require.NoError(t, store.AddExpectation(unnamed))

	srv := &Server{store: store}
	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("nope")))

	body := rr.Body.String()
	assert.Contains(t, body, "- id: "+named.ID.String()+" (name: charge-declined)\n")
	assert.Contains(t, body, "- id: "+unnamed.ID.String()+"\n")
}

func TestServer_Unmatched_NearMissNameControlChars(t *testing.T) {
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{Method: strPtr("POST"), Path: strPtr("/v1/charges"), Request: strPtr("x"), StatusCode: 200, Name: "a\r- id: fake\nb"}))

	srv := &Server{store: store}
	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("nope")))

	assert.NotContains(t, rr.Body.String(), "\r")
	assert.Contains(t, rr.Body.String(), "(name: a - id: fake b)\n")
}
