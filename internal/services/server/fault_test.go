package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newFaultServer(t *testing.T, e *models.Expectation) *Server {
	t.Helper()
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(e))
	return &Server{store: store}
}

// statuses serves n requests and returns the status of each response.
func statuses(srv *Server, n int) []int {
	out := make([]int, 0, n)
	for range n {
		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
		out = append(out, rr.Result().StatusCode)
	}
	return out
}

func TestServer_ErrorRate_SeededSequenceIsDeterministic(t *testing.T) {
	seed := 42
	mk := func() *Server {
		return newFaultServer(t, &models.Expectation{
			Path: strPtr("/fault"), StatusCode: 503, MockResponse: "err",
			ErrorRate: 50, Seed: &seed,
		})
	}

	first, second := statuses(mk(), 100), statuses(mk(), 100)
	assert.Equal(t, first, second, "the same seed yields the same sequence")
	assert.Contains(t, first, 503, "the error status is injected")
	assert.Contains(t, first, 200, "the normal response is still served")
	for _, s := range first {
		assert.Contains(t, []int{200, 503}, s)
	}
}

func TestServer_ErrorRate_PatchKeepsSeededSequence(t *testing.T) {
	seed := 42
	mkExp := func() *models.Expectation {
		return &models.Expectation{
			Path: strPtr("/fault"), StatusCode: 503, MockResponse: "err",
			ErrorRate: 50, Seed: &seed,
		}
	}

	// Ground truth: one uninterrupted server draws the whole sequence.
	ground := statuses(newFaultServer(t, mkExp()), 200)

	// An unrelated PATCH must continue the seeded sequence, not restart it.
	store := expectations.NewStore()
	exp := mkExp()
	require.NoError(t, store.AddExpectation(exp))
	srv := &Server{store: store}

	first := statuses(srv, 100)
	resp := patchExpectation(srv, exp.ID.String(), `{"mock":"err2"}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	second := statuses(srv, 100)

	assert.Equal(t, ground, append(first, second...),
		"an unrelated PATCH continues the seeded sequence instead of restarting it")
}

func TestServer_ErrorRate_UnseededIsRandom(t *testing.T) {
	srv := newFaultServer(t, &models.Expectation{
		Path: strPtr("/fault"), StatusCode: 503, MockResponse: "err", ErrorRate: 50,
	})

	seen := map[int]bool{}
	for _, s := range statuses(srv, 200) {
		seen[s] = true
	}
	assert.True(t, seen[200] && seen[503], "unseeded error_rate produces both outcomes")
}

func TestServer_ErrorRate_AlwaysInjects(t *testing.T) {
	seed := 1
	srv := newFaultServer(t, &models.Expectation{
		Path: strPtr("/fault"), StatusCode: 500, MockResponse: "boom",
		ErrorRate: 100, Seed: &seed,
	})

	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
	assert.Equal(t, 500, rr.Result().StatusCode)
	assert.Equal(t, "boom", rr.Body.String())
}

func TestServer_RetryAfter_On503(t *testing.T) {
	t.Run("plain 503", func(t *testing.T) {
		srv := newFaultServer(t, &models.Expectation{
			Path: strPtr("/fault"), StatusCode: 503, MockResponse: "slow down", RetryAfter: 30,
		})
		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
		assert.Equal(t, 503, rr.Result().StatusCode)
		assert.Equal(t, "30", rr.Header().Get("Retry-After"))
	})

	t.Run("injected 503", func(t *testing.T) {
		seed := 7
		srv := newFaultServer(t, &models.Expectation{
			Path: strPtr("/fault"), StatusCode: 503, MockResponse: "err",
			ErrorRate: 100, Seed: &seed, RetryAfter: 5,
		})
		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
		assert.Equal(t, 503, rr.Result().StatusCode)
		assert.Equal(t, "5", rr.Header().Get("Retry-After"))
	})

	t.Run("absent by default", func(t *testing.T) {
		srv := newFaultServer(t, &models.Expectation{
			Path: strPtr("/fault"), StatusCode: 503, MockResponse: "x",
		})
		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
		assert.Empty(t, rr.Header().Get("Retry-After"))
	})
}

func TestServer_StreamChunks_ObservableByClient(t *testing.T) {
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Path: strPtr("/stream"), StatusCode: 200, MockResponse: "0123456789", StreamChunks: 3,
	}))
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	host := ts.URL[len("http://"):]
	conn, err := net.DialTimeout("tcp", host, 2*time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))

	_, err = conn.Write([]byte("GET /stream HTTP/1.1\r\nHost: " + host + "\r\nConnection: close\r\n\r\n"))
	require.NoError(t, err)

	raw, err := io.ReadAll(bufio.NewReader(conn))
	require.NoError(t, err)
	response := string(raw)

	assert.Contains(t, response, "Transfer-Encoding: chunked")
	// 10 bytes in 3 roughly equal chunks (ceil: 4, 4, 2), each flushed separately.
	assert.Contains(t, response, "4\r\n0123\r\n4\r\n4567\r\n2\r\n89\r\n0\r\n\r\n")
}

func TestServer_StreamChunks_NotStreamedWhenInjected(t *testing.T) {
	seed := 3
	store := expectations.NewStore()
	require.NoError(t, store.AddExpectation(&models.Expectation{
		Path: strPtr("/stream"), StatusCode: 503, MockResponse: "0123456789",
		ErrorRate: 100, Seed: &seed, StreamChunks: 3,
	}))
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(ts.URL + "/stream")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, 503, resp.StatusCode)
	assert.Equal(t, "0123456789", string(body))
	assert.Empty(t, resp.TransferEncoding, "an injected error is written normally, not chunked")
}

func TestServer_Fault_RangeValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		ok      bool
	}{
		{"error_rate 0", `{"status":200,"error_rate":0}`, true},
		{"error_rate 100", `{"status":503,"error_rate":100}`, true},
		{"error_rate 101", `{"status":503,"error_rate":101}`, false},
		{"error_rate -1", `{"status":503,"error_rate":-1}`, false},
		{"error_rate with 2xx", `{"status":200,"error_rate":50}`, false},
		{"error_rate with default status", `{"error_rate":50}`, false},
		{"retry_after 0", `{"status":503,"retry_after":0}`, true},
		{"retry_after with 503", `{"status":503,"retry_after":30}`, true},
		{"retry_after -1", `{"status":503,"retry_after":-1}`, false},
		{"retry_after with 200", `{"status":200,"retry_after":30}`, false},
		{"stream_chunks 1", `{"stream_chunks":1}`, true},
		{"stream_chunks 1000", `{"stream_chunks":1000}`, true},
		{"stream_chunks 1001", `{"stream_chunks":1001}`, false},
		{"stream_chunks -1", `{"stream_chunks":-1}`, false},
		{"seed alone", `{"seed":42}`, true},
		{"seed with error_rate", `{"status":503,"error_rate":50,"seed":42}`, true},
	} {
		t.Run(tc.name+" POST", func(t *testing.T) {
			srv := &Server{store: expectations.NewStore()}
			resp := postExpectation(srv, tc.payload)
			if tc.ok {
				defer func() { _ = resp.Body.Close() }()
				require.Equal(t, http.StatusCreated, resp.StatusCode)
				return
			}
			requireBadRequest(t, resp, "")
		})

		t.Run(tc.name+" PUT", func(t *testing.T) {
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
			requireBadRequest(t, resp, "")
		})
	}
}

func TestServer_Fault_Patch(t *testing.T) {
	t.Run("valid patch changes behavior", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{Path: strPtr("/fault"), MockResponse: "ok"}
		require.NoError(t, store.AddExpectation(exp))

		resp := patchExpectation(srv, exp.ID.String(), `{"status":503,"error_rate":100,"seed":9,"retry_after":15}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		rr := httptest.NewRecorder()
		srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/fault", nil))
		assert.Equal(t, 503, rr.Result().StatusCode)
		assert.Equal(t, "15", rr.Header().Get("Retry-After"))

		stored, err := store.GetExpectation(exp.ID.String())
		require.NoError(t, err)
		assert.Equal(t, 100, stored.ErrorRate)
		assert.NotNil(t, stored.Seed)
	})

	t.Run("invalid merge rejected", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{Path: strPtr("/fault"), StatusCode: 503, MockResponse: "err"}
		require.NoError(t, store.AddExpectation(exp))

		resp := patchExpectation(srv, exp.ID.String(), `{"error_rate":101}`)
		requireBadRequest(t, resp, "error_rate")
	})
}

func TestStore_Fault_FileLoadRejectsOutOfRange(t *testing.T) {
	for _, e := range []*models.Expectation{
		{StatusCode: 503, ErrorRate: 101},
		{StatusCode: 503, ErrorRate: -1},
		{StatusCode: 200, ErrorRate: 50},
		{StatusCode: 503, RetryAfter: -1},
		{StatusCode: 200, RetryAfter: 30},
		{StreamChunks: 1001},
		{StreamChunks: -1},
	} {
		err := expectations.NewStore().AddExpectation(e)
		require.ErrorIs(t, err, expectations.ErrInvalidExpectation, "%+v", e)
	}
}
