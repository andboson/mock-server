package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/andboson/mock-server/internal/models"
	"github.com/andboson/mock-server/internal/services/expectations"
	"github.com/andboson/mock-server/pkg/client"

	"github.com/stretchr/testify/require"
)

func TestServer_AddExpectationHandler(t *testing.T) {
	t.Run("Valid expectation", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		expJSON := `{"method":"GET","path":"/new","status":200,"mock":"ok"}`
		req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(expJSON))
		w := httptest.NewRecorder()

		srv.AddExpectationHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusCreated, resp.StatusCode)

		// Check response body for ID
		var respBody map[string]any
		err := json.NewDecoder(resp.Body).Decode(&respBody)
		require.NoError(t, err)
		require.Contains(t, respBody, "id")
		require.NotEmpty(t, respBody["id"])

		// Verify expectation was added
		storedExps := store.DumpAvailableExpectations()
		require.Len(t, storedExps, 1)
		require.Equal(t, "/new", *storedExps[0].Path)
		require.Equal(t, respBody["id"], storedExps[0].ID.String())
	})

	t.Run("Invalid method", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		req := httptest.NewRequest(http.MethodGet, "/api/expectation", nil)
		w := httptest.NewRecorder()

		srv.AddExpectationHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
	})

	t.Run("Invalid JSON", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(`{invalid`))
		w := httptest.NewRecorder()

		srv.AddExpectationHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func TestServer_CheckExpectationHandler(t *testing.T) {
	t.Run("Expectation found and matched", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		// Add expectation via handler first to get ID
		expJSON := `{"method":"GET","path":"/test","status":200,"mock":"ok"}`
		req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(expJSON))
		w := httptest.NewRecorder()
		srv.AddExpectationHandler(w, req)

		var addResp map[string]string
		_ = json.NewDecoder(w.Result().Body).Decode(&addResp)
		id := addResp["id"]

		// create http request that matches the expectation
		reqMatch := httptest.NewRequest(http.MethodGet, "/test", nil)
		wMatch := httptest.NewRecorder()
		srv.ServeMocks(wMatch, reqMatch)

		respMatch := wMatch.Result()
		defer func() { _ = respMatch.Body.Close() }()
		require.Equal(t, http.StatusOK, respMatch.StatusCode)

		// Check
		reqCheck := httptest.NewRequest(http.MethodGet, "/api/expectation/"+id, nil)
		reqCheck.SetPathValue("id", id)
		wCheck := httptest.NewRecorder()
		srv.CheckExpectationHandler(wCheck, reqCheck)

		respCheck := wCheck.Result()
		defer func() { _ = respCheck.Body.Close() }()

		require.Equal(t, http.StatusOK, respCheck.StatusCode)

		var checkResp map[string]any
		err := json.NewDecoder(respCheck.Body).Decode(&checkResp)
		require.NoError(t, err)
		require.Equal(t, true, checkResp["matched"])
		// JSON numbers are float64
		require.Equal(t, float64(1), checkResp["matched_count"])
	})

	t.Run("Expectation not found", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		id := "invalid-id"
		req := httptest.NewRequest(http.MethodGet, "/api/expectation/"+id, nil)
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		srv.CheckExpectationHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("Missing ID", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{
			store: store,
		}

		// If path param is missing, we simulate empty ID if possible or null path value
		req := httptest.NewRequest(http.MethodGet, "/api/expectation/", nil)
		// In Go 1.22 mux, if {id} is missing it likely won't match.
		// But here we test the handler directly. If PathValue returns empty string.
		req.SetPathValue("id", "")
		w := httptest.NewRecorder()
		srv.CheckExpectationHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func TestServer_GetAllExpectationsHandler(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{
		store: store,
	}

	// Add some expectations
	exps := []string{
		`{"method":"GET","path":"/1","status":200,"mock":"1"}`,
		`{"method":"POST","path":"/2","status":201,"mock":"2"}`,
	}

	for _, expJSON := range exps {
		req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(expJSON))
		w := httptest.NewRecorder()
		srv.AddExpectationHandler(w, req)
		require.Equal(t, http.StatusCreated, w.Result().StatusCode)
	}

	// Get all
	req := httptest.NewRequest(http.MethodGet, "/api/expectations", nil)
	w := httptest.NewRecorder()

	srv.GetAllExpectationsHandler(w, req)

	resp := w.Result()
	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))

	var respExps []models.Expectation
	err := json.NewDecoder(resp.Body).Decode(&respExps)
	require.NoError(t, err)
	require.Len(t, respExps, 2)
}

func putExpectation(srv *Server, id, body string) *http.Response {
	req := httptest.NewRequest(http.MethodPut, "/api/expectation/"+id, bytes.NewBufferString(body))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	srv.UpdateExpectationHandler(w, req)
	return w.Result()
}

func TestServer_FileMockRejectedViaAPI(t *testing.T) {
	t.Run("POST rejects @file", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(`{"mock":"@/etc/hostname"}`))
		w := httptest.NewRecorder()
		srv.AddExpectationHandler(w, req)
		require.Equal(t, http.StatusBadRequest, w.Result().StatusCode)
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("PUT rejects @file on plain expectation", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{MockResponse: "plain"}
		require.NoError(t, store.AddExpectation(exp))
		resp := putExpectation(srv, exp.ID.String(), `{"mock":"@/etc/hostname"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		got, err := store.GetExpectation(exp.ID.String())
		require.NoError(t, err)
		require.Equal(t, "plain", got.MockResponse)
	})

	t.Run("PUT unchanged @file on file-backed expectation", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		path := filepath.Join(t.TempDir(), "r.json")
		require.NoError(t, os.WriteFile(path, []byte("hi"), 0o600))
		exp := &models.Expectation{MockResponse: "@" + path}
		require.NoError(t, store.AddExpectation(exp))
		resp := putExpectation(srv, exp.ID.String(), `{"mock":"@`+path+`"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("PUT different @file on file-backed expectation", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		path := filepath.Join(t.TempDir(), "r.json")
		require.NoError(t, os.WriteFile(path, []byte("hi"), 0o600))
		exp := &models.Expectation{MockResponse: "@" + path}
		require.NoError(t, store.AddExpectation(exp))
		resp := putExpectation(srv, exp.ID.String(), `{"mock":"@/etc/hostname"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func postExpectation(srv *Server, body string) *http.Response {
	req := httptest.NewRequest(http.MethodPost, "/api/expectation", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.AddExpectationHandler(w, req)
	return w.Result()
}

func requireBadRequest(t *testing.T, resp *http.Response, wantText string) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))
	require.Contains(t, string(body), wantText)
}

func TestServer_UnknownFieldRejected(t *testing.T) {
	const payload = `{"method":"GET","path":"/x","status_code":418}`

	t.Run("POST", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		requireBadRequest(t, postExpectation(srv, payload), `unknown field "status_code"`)
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("PUT", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		exp := &models.Expectation{MockResponse: "plain"}
		require.NoError(t, store.AddExpectation(exp))
		requireBadRequest(t, putExpectation(srv, exp.ID.String(), payload), `unknown field "status_code"`)
		require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse)
	})
}

func TestServer_InvalidRegexRejected(t *testing.T) {
	tests := []struct {
		name    string
		payload string
	}{
		{name: "path", payload: `{"path":"/y("}`},
		{name: "request body", payload: `{"request":"y("}`},
	}

	for _, tt := range tests {
		t.Run("POST "+tt.name, func(t *testing.T) {
			store := expectations.NewStore()
			srv := &Server{store: store}
			requireBadRequest(t, postExpectation(srv, tt.payload), "missing closing )")
			require.Empty(t, store.DumpAvailableExpectations())
		})

		t.Run("PUT "+tt.name, func(t *testing.T) {
			store := expectations.NewStore()
			srv := &Server{store: store}
			exp := &models.Expectation{MockResponse: "plain"}
			require.NoError(t, store.AddExpectation(exp))
			requireBadRequest(t, putExpectation(srv, exp.ID.String(), tt.payload), "missing closing )")
			require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse)
		})
	}
}

func TestServer_UnloadableFileMockRejected(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}
	path := filepath.Join(t.TempDir(), "r.json")
	require.NoError(t, os.WriteFile(path, []byte("hi"), 0o600))
	exp := &models.Expectation{MockResponse: "@" + path}
	require.NoError(t, store.AddExpectation(exp))
	require.NoError(t, os.Remove(path))

	// Re-saving the unchanged file reference is allowed, but the file is gone.
	requireBadRequest(t, putExpectation(srv, exp.ID.String(), `{"mock":"@`+path+`"}`), "no such file")
}

func TestServer_ExportedExpectationCanBeReposted(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}
	created := postExpectation(srv, `{"method":"POST","path":"/e","request":"a.*","status":201,"headers":{"X-A":"1"},"mock":"ok"}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)

	w := httptest.NewRecorder()
	srv.GetAllExpectationsHandler(w, httptest.NewRequest(http.MethodGet, "/api/expectations", nil))
	var exported []json.RawMessage
	require.NoError(t, json.NewDecoder(w.Body).Decode(&exported))
	require.Len(t, exported, 1)

	resp := postExpectation(srv, string(exported[0]))
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
}

// TestServer_GoClientPayloadsAccepted guards against pkg/client sending a field the strict API does not know.
func TestServer_GoClientPayloadsAccepted(t *testing.T) {
	store := expectations.NewStore()
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	c := client.New(ts.URL, nil)
	exp := client.ExpectationCreate{
		Method:       "POST",
		Path:         "/c",
		Request:      "a.*",
		StatusCode:   http.StatusAccepted,
		Headers:      map[string]string{"X-A": "1"},
		MockResponse: "ok",
	}

	created, err := c.CreateExpectation(context.Background(), exp)
	require.NoError(t, err)

	exp.MockResponse = "updated"
	_, err = c.UpdateExpectation(context.Background(), created.ID, exp)
	require.NoError(t, err)
	require.Equal(t, "updated", store.DumpAvailableExpectations()[0].MockResponse)
}
