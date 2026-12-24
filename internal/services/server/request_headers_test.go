package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"
	"github.com/andboson/mock-server/v2/pkg/client"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServer_RequestHeaders_Matching(t *testing.T) {
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method:         strPtr("POST"),
		Path:           strPtr("/v1/charges"),
		RequestHeaders: map[string]string{"X-Tenant": "acme", "Authorization": "*"},
		StatusCode:     http.StatusCreated,
		MockResponse:   "created",
	}))
	srv := &Server{store: store}

	tests := []struct {
		name    string
		headers http.Header
		want    int
	}{
		{"all rules match", http.Header{"X-Tenant": {"acme"}, "Authorization": {"Bearer x"}}, http.StatusCreated},
		{"header name match is case insensitive", http.Header{"x-tenant": {"acme"}, "authorization": {"Bearer x"}}, http.StatusCreated},
		{"exact value differs", http.Header{"X-Tenant": {"globex"}, "Authorization": {"Bearer x"}}, http.StatusNotFound},
		{"required header missing", http.Header{"X-Tenant": {"acme"}}, http.StatusNotFound},
		{"repeated header any value matches", http.Header{"X-Tenant": {"globex", "acme"}, "Authorization": {"Bearer x"}}, http.StatusCreated},
		{"no headers at all", nil, http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(""))
			req.Header = tt.headers
			rr := httptest.NewRecorder()
			srv.ServeMocks(rr, req)
			assert.Equal(t, tt.want, rr.Code)
		})
	}
}

func TestServer_RequestHeaders_NewestWins(t *testing.T) {
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method: strPtr("POST"), Path: strPtr("/x"),
		RequestHeaders: map[string]string{"X-Tenant": "acme"},
		StatusCode:     http.StatusCreated, MockResponse: "acme",
	}))
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method: strPtr("POST"), Path: strPtr("/x"),
		RequestHeaders: map[string]string{"X-Tenant": "globex"},
		StatusCode:     http.StatusOK, MockResponse: "globex",
	}))
	srv := &Server{store: store}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(""))
	req.Header.Set("X-Tenant", "globex")
	srv.ServeMocks(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "globex", rr.Body.String())

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(""))
	req.Header.Set("X-Tenant", "acme")
	srv.ServeMocks(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code)
	assert.Equal(t, "acme", rr.Body.String())
}

func TestServer_RequestHeaders_NearMiss(t *testing.T) {
	store := expectations.NewStore()
	e := &models.Expectation{
		Method:         strPtr("POST"),
		Path:           strPtr("/v1/charges"),
		RequestHeaders: map[string]string{"X-Tenant": "acme"},
		StatusCode:     http.StatusCreated,
	}
	require.NoError(t, store.AddExpectation(e))
	srv := &Server{store: store}

	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader("")))

	require.Equal(t, http.StatusNotFound, rr.Code)
	assert.Contains(t, rr.Body.String(), "near misses")
	assert.Contains(t, rr.Body.String(), e.ID.String())
}

func TestServer_RequestHeaders_AcceptedViaAPI(t *testing.T) {
	const payload = `{"method":"POST","path":"/x","request_headers":{"X-Tenant":"acme","Authorization":"*","X-Optional":""},"status":201,"mock":"ok"}`

	store := expectations.NewStore()
	srv := &Server{store: store}
	resp := postExpectation(srv, payload)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(""))
	req.Header.Set("X-Tenant", "acme")
	req.Header.Set("Authorization", "Bearer x")
	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code)
	assert.Equal(t, "ok", rr.Body.String())
}

func TestServer_RequestHeaders_InvalidRejected(t *testing.T) {
	const payload = `{"method":"POST","path":"/x","request_headers":{"X-A":"re:["}}`

	t.Run("POST", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		requireBadRequest(t, postExpectation(srv, payload), "request_headers")
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("PUT", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{MockResponse: "plain"}
		require.NoError(t, store.AddExpectation(exp))
		requireBadRequest(t, putExpectation(srv, exp.ID.String(), payload), "request_headers")
		require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse)
	})
}

// TestServer_GoClientRequestHeaders guards the whole chain: pkg/client payload ->
// strict API decode -> store -> request_headers matching.
func TestServer_GoClientRequestHeaders(t *testing.T) {
	store := expectations.NewStore()
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	c := client.New(ts.URL, nil)
	created, err := c.CreateExpectation(t.Context(), client.ExpectationCreate{
		Method:         "POST",
		Path:           "/c",
		RequestHeaders: map[string]string{"X-Tenant": "acme", "Authorization": "*"},
		StatusCode:     http.StatusOK,
		MockResponse:   "ok",
	})
	require.NoError(t, err)
	require.NotEmpty(t, created.ID)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/c", strings.NewReader(""))
	require.NoError(t, err)
	req.Header.Set("X-Tenant", "acme")
	req.Header.Set("Authorization", "Bearer x")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	noHeader, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/c", strings.NewReader(""))
	require.NoError(t, err)
	resp, err = http.DefaultClient.Do(noHeader)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	exps, err := c.GetExpectations(t.Context())
	require.NoError(t, err)
	require.Len(t, exps, 1)
	assert.Equal(t, map[string]string{"X-Tenant": "acme", "Authorization": "*"}, exps[0].RequestHeaders)
}
