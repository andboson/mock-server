package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newDelayServer(t *testing.T, delayMS int) (*Server, *expectations.Store) {
	t.Helper()
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Path: strPtr("/slow"), StatusCode: 200, MockResponse: "ok", DelayMS: delayMS,
	}))

	return &Server{store: store}, store
}

func TestServer_DelayMS_Delays(t *testing.T) {
	srv, _ := newDelayServer(t, 100)
	rr := httptest.NewRecorder()

	start := time.Now()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/slow", nil))

	assert.GreaterOrEqual(t, time.Since(start), 100*time.Millisecond)
	assert.Equal(t, "ok", rr.Body.String())
}

func TestServer_DelayMS_NoDelayByDefault(t *testing.T) {
	srv, _ := newDelayServer(t, 0)
	rr := httptest.NewRecorder()

	start := time.Now()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/slow", nil))

	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, "ok", rr.Body.String())
}

func TestServer_DelayMS_CancelledByClient(t *testing.T) {
	srv, store := newDelayServer(t, 5000)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rr := httptest.NewRecorder()

	start := time.Now()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(ctx))

	assert.Less(t, time.Since(start), 2*time.Second)
	assert.Empty(t, rr.Body.String())
	assert.Len(t, store.GetHistory(false), 1, "history is recorded before the delay")
}

func TestServer_DelayMS_RangeValidation(t *testing.T) {
	for _, tc := range []struct {
		payload string
		ok      bool
	}{
		{`{"delay_ms":0}`, true},
		{`{"delay_ms":60000}`, true},
		{`{"delay_ms":60001}`, false},
		{`{"delay_ms":-1}`, false},
	} {
		t.Run("POST "+tc.payload, func(t *testing.T) {
			srv := &Server{store: expectations.NewStore()}
			resp := postExpectation(srv, tc.payload)
			if tc.ok {
				defer func() { _ = resp.Body.Close() }()
				require.Equal(t, http.StatusCreated, resp.StatusCode)
				return
			}
			requireBadRequest(t, resp, "delay_ms")
		})

		t.Run("PUT "+tc.payload, func(t *testing.T) {
			store := expectations.NewStore()
			srv := &Server{store: store}
			exp := &models.Expectation{MockResponse: "plain"}
			require.NoError(t, store.AddExpectation(exp))
			resp := putExpectation(srv, exp.ID.String(), tc.payload)
			if tc.ok {
				defer func() { _ = resp.Body.Close() }()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				return
			}
			requireBadRequest(t, resp, "delay_ms")
		})
	}
}

func TestStore_DelayMS_FileLoadRejectsOutOfRange(t *testing.T) {
	err := expectations.NewStore().AddExpectation(&models.Expectation{DelayMS: models.MaxDelayMS + 1})
	require.ErrorIs(t, err, expectations.ErrInvalidExpectation)
}
