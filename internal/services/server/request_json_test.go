package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andboson/mock-server/internal/models"
	"github.com/andboson/mock-server/internal/services/expectations"
	"github.com/andboson/mock-server/pkg/client"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServer_RequestJSON_Matching(t *testing.T) {
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Method:       strPtr("POST"),
		Path:         strPtr("/v1/charges"),
		RequestJSON:  models.JSONMessage(`{"amount":100}`),
		StatusCode:   http.StatusCreated,
		MockResponse: "created",
	}))
	srv := &Server{store: store}

	tests := []struct {
		body string
		want int
	}{
		{`{"amount":100,"currency":"usd"}`, http.StatusCreated}, // extra keys ignored
		{`{ "amount" : 100 }`, http.StatusCreated},              // whitespace and key order irrelevant
		{`{"amount":100.0}`, http.StatusCreated},                // numbers compare by value
		{`{"amount":101}`, http.StatusNotFound},                 // different value
		{`{"currency":"usd"}`, http.StatusNotFound},             // key missing
		{`not json`, http.StatusNotFound},                       // body is not JSON
		{``, http.StatusNotFound},                               // empty body never matches
	}

	for _, tt := range tests {
		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(tt.body)))
		assert.Equal(t, tt.want, rr.Code, "body %q", tt.body)
	}
}

func TestServer_RequestJSON_BothSetRejected(t *testing.T) {
	const payload = `{"method":"POST","path":"/x","request":"a.*","request_json":{"a":1}}`

	t.Run("POST", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		requireBadRequest(t, postExpectation(srv, payload), "cannot both be set")
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("PUT", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{MockResponse: "plain"}
		require.NoError(t, store.AddExpectation(exp))
		requireBadRequest(t, putExpectation(srv, exp.ID.String(), payload), "cannot both be set")
		require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse)
	})
}

func TestServer_RequestJSON_InvalidRejected(t *testing.T) {
	const payload = `{"method":"POST","path":"/x","request_json":{"a":}}`

	t.Run("POST", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		requireBadRequest(t, postExpectation(srv, payload), "Invalid request body")
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("PUT", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{MockResponse: "plain"}
		require.NoError(t, store.AddExpectation(exp))
		requireBadRequest(t, putExpectation(srv, exp.ID.String(), payload), "Invalid request body")
		require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse)
	})
}

func TestServer_RequestJSON_NearMiss(t *testing.T) {
	store := expectations.NewStore()
	e := &models.Expectation{
		Method:      strPtr("POST"),
		Path:        strPtr("/v1/charges"),
		RequestJSON: models.JSONMessage(`{"amount":100}`),
		StatusCode:  http.StatusCreated,
	}
	require.NoError(t, store.AddExpectation(e))
	srv := &Server{store: store}

	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amount":101}`)))

	require.Equal(t, http.StatusNotFound, rr.Code)
	assert.Contains(t, rr.Body.String(), "near misses")
	assert.Contains(t, rr.Body.String(), e.ID.String())
}

// TestServer_GoClientRequestJSON guards the whole chain: pkg/client payload ->
// strict API decode -> store -> request_json matching.
func TestServer_GoClientRequestJSON(t *testing.T) {
	store := expectations.NewStore()
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	c := client.New(ts.URL, nil)
	created, err := c.CreateExpectation(context.Background(), client.ExpectationCreate{
		Method:       "POST",
		Path:         "/c",
		RequestJSON:  json.RawMessage(`{"a":1}`),
		StatusCode:   http.StatusOK,
		MockResponse: "ok",
	})
	require.NoError(t, err)
	require.NotEmpty(t, created.ID)

	resp, err := http.Post(ts.URL+"/c", "application/json", strings.NewReader(`{"a":1,"b":2}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	exps, err := c.GetExpectations(context.Background())
	require.NoError(t, err)
	require.Len(t, exps, 1)
	assert.JSONEq(t, `{"a":1}`, string(exps[0].RequestJSON))
}
