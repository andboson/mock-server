package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"
	"github.com/andboson/mock-server/v2/pkg/client"

	"github.com/google/uuid"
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

func patchExpectation(srv *Server, id, body string) *http.Response {
	req := httptest.NewRequest(http.MethodPatch, "/api/expectation/"+id, bytes.NewBufferString(body))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	srv.PatchExpectationHandler(w, req)
	return w.Result()
}

func TestServer_PatchExpectationKeepsOmittedFields(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	created := postExpectation(srv, `{"name":"happy","times":5,"delay_ms":200,"method":"GET","path":"/t","mock":"ok"}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)

	id := store.DumpAvailableExpectations()[0].ID.String()
	resp := patchExpectation(srv, id, `{"method":"GET","path":"/t","request":"old","mock":"new"}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	got := store.DumpAvailableExpectations()[0]
	require.Equal(t, "happy", got.Name)
	require.NotNil(t, got.Times)
	require.Equal(t, 5, *got.Times)
	require.Equal(t, 200, got.DelayMS)
	require.Equal(t, "new", got.MockResponse)
	require.NotNil(t, got.Request)
	require.Equal(t, "old", *got.Request)
}

func TestServer_PatchUnknownFieldRejected(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}
	require.NoError(t, store.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "plain"}))
	id := store.DumpAvailableExpectations()[0].ID.String()

	resp := patchExpectation(srv, id, `{"status_code":418}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	resp2 := patchExpectation(srv, id, `{"matched_count":3}`) // not a documented PATCH field
	defer func() { _ = resp2.Body.Close() }()
	require.Equal(t, http.StatusBadRequest, resp2.StatusCode)

	got := store.DumpAvailableExpectations()[0]
	require.Equal(t, "plain", got.MockResponse)
	require.Equal(t, "GET", *got.Method)
}

func TestServer_PatchInvalidMergeRejected(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}
	require.NoError(t, store.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(2), MockResponse: "ok"}))
	id := store.DumpAvailableExpectations()[0].ID.String()

	resp := patchExpectation(srv, id, `{"times":0}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	got := store.DumpAvailableExpectations()[0]
	require.Equal(t, 2, *got.Times)
}

func TestServer_PatchFileMockChecked(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "file.json")
	require.NoError(t, os.WriteFile(filePath, []byte(`{"source": "file"}`), 0o600))

	t.Run("A plain expectation rejects a different @file source", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		require.NoError(t, store.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/plain"), MockResponse: "plain"}))
		id := store.DumpAvailableExpectations()[0].ID.String()

		resp := patchExpectation(srv, id, `{"mock":"@`+filePath+`"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("A file-backed expectation keeps the same source through a patch", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		require.NoError(t, store.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/file"), MockResponse: `{"source": "file"}`, FileSourceOriginal: "@" + filePath}))
		id := store.DumpAvailableExpectations()[0].ID.String()

		resp := patchExpectation(srv, id, `{"mock":"@`+filePath+`"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "@"+filePath, store.DumpAvailableExpectations()[0].MockResponse)

		got, err := store.GetExpectation(id)
		require.NoError(t, err)
		require.Equal(t, `{"source": "file"}`, got.MockResponse) // the content loaded at startup, which is what gets served
	})

	t.Run("A file-backed expectation switches to a plain mock", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		require.NoError(t, store.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/file"), MockResponse: `{"source": "file"}`, FileSourceOriginal: "@" + filePath}))
		id := store.DumpAvailableExpectations()[0].ID.String()

		resp := patchExpectation(srv, id, `{"mock":"plain"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "plain", store.DumpAvailableExpectations()[0].MockResponse) // no stale @path from the old file source
	})
}

func TestServer_PatchExpectationNotFound(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	resp := patchExpectation(srv, "missing-id", `{"mock":"x"}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestServer_PutExpectationNotFound(t *testing.T) {
	srv := &Server{store: expectations.NewStore()}

	resp := putExpectation(srv, "missing-id", `{"mock":"x"}`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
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
		exp := &models.Expectation{MockResponse: "hi", FileSourceOriginal: "@" + path}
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
		exp := &models.Expectation{MockResponse: "hi", FileSourceOriginal: "@" + path}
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

func TestServer_NullRejected(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name, body, want string
		send             func(*Server, string) *http.Response
	}{
		{"POST null", `null`, "expected a JSON object", postExpectation},
		{"PUT null", `null`, "expected a JSON object", func(srv *Server, body string) *http.Response {
			return putExpectation(srv, id.String(), body)
		}},
		{"PUT null entry", `[{"path":"/x"}, null]`, "expectation at index 1 is null", func(srv *Server, body string) *http.Response {
			w := httptest.NewRecorder()
			srv.ReplaceExpectationsHandler(w, httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(body)))

			return w.Result()
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := expectations.NewStore()
			require.NoError(t, store.AddExpectation(&models.Expectation{ID: id, Path: new("/old"), MockResponse: "old"}))
			before := store.DumpAvailableExpectations()

			requireBadRequest(t, tt.send(&Server{store: store}, tt.body), tt.want)
			require.Equal(t, before, store.DumpAvailableExpectations())
		})
	}
}

func TestServer_PatchNullChangesNothing(t *testing.T) {
	store := expectations.NewStore()
	exp := &models.Expectation{Path: new("/old"), MockResponse: "old"}
	require.NoError(t, store.AddExpectation(exp))
	before := store.DumpAvailableExpectations()

	resp := patchExpectation(&Server{store: store}, exp.ID.String(), `null`)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, before, store.DumpAvailableExpectations())
}

// strictBodyEndpoints are the endpoints that store expectations; wrap turns one expectation into a body.
var strictBodyEndpoints = []struct {
	name, method, path string
	wrap               func(object string) string
}{
	{"POST", http.MethodPost, "/api/expectation", func(object string) string { return object }},
	{"PUT", http.MethodPut, "/api/expectation/" + strictBodyID, func(object string) string { return object }},
	{"PATCH", http.MethodPatch, "/api/expectation/" + strictBodyID, func(object string) string { return object }},
	{"PUT all", http.MethodPut, "/api/expectations", func(object string) string { return "[" + object + "]" }},
}

const strictBodyID = "11111111-1111-1111-1111-111111111111"

func Test_decodeStrict_refusedBodyChangesNothing(t *testing.T) {
	const (
		object   = `{"id":"` + strictBodyID + `","path":"/new","mock":"new"}`
		trailing = "unexpected data after the JSON value"
		tooLarge = "Request body too large"
	)

	for _, ep := range strictBodyEndpoints {
		body := ep.wrap(object)
		overLimit := maxRequestBodyBytes + 1 - len(body)
		tests := []struct {
			name, body, want string
			status           int
		}{
			{"text after the value", body + ` garbage`, trailing, http.StatusBadRequest},
			{"second value", body + ` {}`, trailing, http.StatusBadRequest},
			{"truncated second value", body + ` tru`, trailing, http.StatusBadRequest},
			{"stray bracket", body + `]`, trailing, http.StatusBadRequest},
			{"stray brace", body + ` }`, trailing, http.StatusBadRequest},
			{"value one byte over the limit", ep.wrap(strings.Replace(object, `"new"`, `"new`+strings.Repeat("x", overLimit)+`"`, 1)), tooLarge, http.StatusRequestEntityTooLarge},
			{"whitespace one byte over the limit", body + strings.Repeat(" ", overLimit), tooLarge, http.StatusRequestEntityTooLarge},
		}

		for _, tt := range tests {
			t.Run(ep.name+" "+tt.name, func(t *testing.T) {
				t.Parallel()
				srv, store := newTestServer(t)
				require.NoError(t, store.AddExpectation(&models.Expectation{ID: uuid.MustParse(strictBodyID), Path: new("/old"), MockResponse: "old"}))
				before := store.DumpAvailableExpectations()

				resp := do(srv, ep.method, ep.path, tt.body)
				require.Equal(t, tt.status, resp.Code)
				require.Contains(t, resp.Body.String(), tt.want)
				require.Equal(t, before, store.DumpAvailableExpectations())
			})
		}
	}
}

func Test_decodeStrict_readErrorAfterValue(t *testing.T) {
	const object = `{"path":"/new","mock":"new"}`

	for _, ep := range strictBodyEndpoints {
		body := ep.wrap(object)
		tests := []struct{ name, rest, want string }{
			{"cut connection", fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body)+10, body), "unexpected EOF"},
			{"malformed chunk", fmt.Sprintf("Transfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\nzz\r\n", len(body), body), "invalid byte in chunk length"},
		}

		for _, tt := range tests {
			t.Run(ep.name+" "+tt.name, func(t *testing.T) {
				srv, store := newTestServer(t)
				require.NoError(t, store.AddExpectation(&models.Expectation{ID: uuid.MustParse(strictBodyID), Path: new("/old"), MockResponse: "old"}))
				before := store.DumpAvailableExpectations()

				raw := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: localhost\r\n%s", ep.method, ep.path, tt.rest)
				req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
				require.NoError(t, err)

				resp := httptest.NewRecorder()
				srv.server.Handler.ServeHTTP(resp, req)
				require.Equal(t, http.StatusBadRequest, resp.Code)
				require.Contains(t, resp.Body.String(), "Invalid request body: "+tt.want)
				require.Equal(t, before, store.DumpAvailableExpectations())
			})
		}
	}
}

func Test_decodeStrict_acceptedBody(t *testing.T) {
	const object = `{"path":"/new","mock":"new"}`

	for _, ep := range strictBodyEndpoints {
		body := ep.wrap(object)
		fill := maxRequestBodyBytes - len(body)
		tests := []struct{ name, body, mock string }{
			{"trailing whitespace", body + " \r\n\t", "new"},
			{"value of exactly the limit", ep.wrap(`{"path":"/new","mock":"new` + strings.Repeat("x", fill) + `"}`), "new" + strings.Repeat("x", fill)},
			{"whitespace up to the limit", body + strings.Repeat(" ", fill), "new"},
		}

		for _, tt := range tests {
			t.Run(ep.name+" "+tt.name, func(t *testing.T) {
				t.Parallel()
				srv, store := newTestServer(t)
				require.NoError(t, store.AddExpectation(&models.Expectation{ID: uuid.MustParse(strictBodyID), Path: new("/old"), MockResponse: "old"}))

				resp := do(srv, ep.method, ep.path, tt.body)
				require.Less(t, resp.Code, 300, resp.Body.String())

				stored := store.DumpAvailableExpectations()
				require.True(t, slices.ContainsFunc(stored, func(e models.Expectation) bool {
					return *e.Path == "/new" && e.MockResponse == tt.mock
				}), "the new expectation is not stored")
			})
		}
	}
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

func TestServer_ResavedFileMockKeepsStartupContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	require.NoError(t, os.WriteFile(path, []byte("changed since startup"), 0o600))

	for name, source := range map[string]string{"changed file": "@" + path, "missing file": "@" + path + ".gone"} {
		t.Run(name, func(t *testing.T) {
			store := expectations.NewStore()
			srv := &Server{store: store}
			exp := &models.Expectation{MockResponse: "@startup text", FileSourceOriginal: source}
			require.NoError(t, store.AddExpectation(exp))
			id := exp.ID.String()

			for _, save := range []func() *http.Response{
				func() *http.Response { return putExpectation(srv, id, `{"mock":"`+source+`","delay_ms":1}`) },
				func() *http.Response { return patchExpectation(srv, id, `{"mock":"`+source+`","delay_ms":2}`) },
				func() *http.Response { return patchExpectation(srv, id, `{"delay_ms":3}`) },
			} {
				resp := save()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.NoError(t, resp.Body.Close())

				got, err := store.GetExpectation(id)
				require.NoError(t, err)
				require.Equal(t, "@startup text", got.MockResponse)
				require.Equal(t, source, store.DumpAvailableExpectations()[0].MockResponse)
			}
		})
	}
}

func Test_serveProxy_atResponseIsNotReadAsFile(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("TOP-SECRET"), 0o600))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("@" + secret))
	}))
	t.Cleanup(upstream.Close)

	store := expectations.NewStore()
	srv := &Server{store: store}
	srv.SetProxyTarget(upstream.URL)
	for range 2 {
		w := httptest.NewRecorder()
		srv.ServeMocks(w, httptest.NewRequest(http.MethodGet, "/up", nil))
		require.Equal(t, "@"+secret, w.Body.String())
	}
	require.Empty(t, store.DumpAvailableExpectations()) // reloading an export would read the text as a path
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
	require.Equal(t, http.StatusOK, resp.StatusCode) // the export carries its ID: upsert, not a duplicate

	require.Len(t, store.DumpAvailableExpectations(), 1)
}

// TestServer_GoClientPayloadsAccepted guards against pkg/client sending a field the strict API does not know.
func TestServer_GoClientPayloadsAccepted(t *testing.T) {
	store := expectations.NewStore()
	ts := httptest.NewServer(NewServer("", nil, store).server.Handler)
	defer ts.Close()

	c := client.New(ts.URL, nil)
	exp := client.ExpectationCreate{
		Name:         "client-named",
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
	require.Equal(t, "client-named", store.DumpAvailableExpectations()[0].Name)

	_, err = c.PatchExpectation(context.Background(), created.ID, client.ExpectationPatch{DelayMS: new(300)})
	require.NoError(t, err)
	require.Equal(t, 300, store.DumpAvailableExpectations()[0].DelayMS)
	require.Equal(t, "client-named", store.DumpAvailableExpectations()[0].Name) // omitted by the patch
}

func TestServer_ReplaceExpectationsHandler(t *testing.T) {
	t.Run("Replaces the whole set and returns fresh IDs in order", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}

		require.NoError(t, store.AddExpectation(&models.Expectation{
			Method: strPtr("GET"),
			Path:   strPtr("/old"),
		}))

		body := `[
			{"id":"11111111-1111-1111-1111-111111111111","method":"GET","path":"/a","status":200,"mock":"a"},
			{"method":"POST","path":"/b","status":201,"mock":"b"}
		]`
		req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(body))
		w := httptest.NewRecorder()

		srv.ReplaceExpectationsHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var ids []string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&ids))
		require.Len(t, ids, 2)
		require.NotContains(t, ids, "11111111-1111-1111-1111-111111111111")

		stored := store.DumpAvailableExpectations()
		require.Len(t, stored, 2)
		require.NotEqual(t, uuid.Nil, stored[0].ID)
		require.NotEqual(t, uuid.Nil, stored[1].ID)
		require.Equal(t, "/a", *stored[0].Path)
		require.Equal(t, "/b", *stored[1].Path)
		require.Equal(t, ids[0], stored[0].ID.String())
		require.Equal(t, ids[1], stored[1].ID.String())
		require.Zero(t, stored[0].MatchedCount)
	})

	t.Run("Invalid element leaves the set untouched", func(t *testing.T) {
		cases := []struct {
			name string
			body string
		}{
			{"invalid path regex", `[{"method":"GET","path":"/[","mock":"ok"}]`},
			{"unknown field", `[{"method":"GET","path":"/ok","mock":"ok","bogus":1}]`},
			{"file mock reference", `[{"method":"GET","path":"/ok","mock":"@/etc/hostname"}]`},
			{"delay out of range", `[{"method":"GET","path":"/ok","mock":"ok","delay_ms":60001}]`},
			{"times zero", `[{"method":"GET","path":"/ok","mock":"ok","times":0}]`},
			{"times negative", `[{"method":"GET","path":"/ok","mock":"ok","times":-1}]`},
			{"malformed JSON", `[{"method":`},
			{"object instead of array", `{"method":"GET","path":"/ok"}`},
			{"null body", `null`},
			{"trailing data", `[] garbage`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				store := expectations.NewStore()
				srv := &Server{store: store}
				require.NoError(t, store.AddExpectation(&models.Expectation{
					Method: strPtr("GET"),
					Path:   strPtr("/old"),
				}))

				req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(tc.body))
				w := httptest.NewRecorder()
				srv.ReplaceExpectationsHandler(w, req)

				resp := w.Result()
				defer func() { _ = resp.Body.Close() }()
				require.Equal(t, http.StatusBadRequest, resp.StatusCode)

				stored := store.DumpAvailableExpectations()
				require.Len(t, stored, 1)
				require.Equal(t, "/old", *stored[0].Path)
			})
		}
	})

	t.Run("Empty array empties the set", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		require.NoError(t, store.AddExpectation(&models.Expectation{
			Method: strPtr("GET"),
			Path:   strPtr("/old"),
		}))

		req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString("[]"))
		w := httptest.NewRecorder()
		srv.ReplaceExpectationsHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var ids []string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&ids))
		require.Empty(t, ids)
		require.Empty(t, store.DumpAvailableExpectations())
	})

	t.Run("File-based expectations do not survive the replace", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}

		mockFile := filepath.Join(t.TempDir(), "mock.txt")
		require.NoError(t, os.WriteFile(mockFile, []byte("from-file"), 0o600))
		require.NoError(t, store.AddExpectation(&models.Expectation{
			Method:             strPtr("GET"),
			Path:               strPtr("/file"),
			MockResponse:       "from-file",
			FileSourceOriginal: "@" + mockFile,
		}))

		body := `[{"method":"GET","path":"/api","status":200,"mock":"ok"}]`
		req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		srv.ReplaceExpectationsHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		stored := store.DumpAvailableExpectations()
		require.Len(t, stored, 1)
		require.Equal(t, "/api", *stored[0].Path)
		require.Equal(t, "ok", stored[0].MockResponse)
		require.Empty(t, stored[0].FileSourceOriginal)
	})

	t.Run("Body too large leaves the set untouched", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		require.NoError(t, store.AddExpectation(&models.Expectation{
			Method: strPtr("GET"),
			Path:   strPtr("/old"),
		}))

		// Whitespace is valid JSON, so the decoder keeps reading until it hits the cap.
		body := "[" + strings.Repeat(" ", maxRequestBodyBytes) + "]"
		req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		srv.ReplaceExpectationsHandler(w, req)

		resp := w.Result()
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)

		stored := store.DumpAvailableExpectations()
		require.Len(t, stored, 1)
		require.Equal(t, "/old", *stored[0].Path)
	})
}

func TestServer_ExpectationName(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	// A named expectation is accepted.
	created := postExpectation(srv, `{"method":"GET","path":"/named","name":"charge-declined","status":200,"mock":"ok"}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)

	// A duplicate name is accepted: name is display-only, never validated.
	dup := postExpectation(srv, `{"method":"GET","path":"/named2","name":"charge-declined","status":200,"mock":"ok"}`)
	defer func() { _ = dup.Body.Close() }()
	require.Equal(t, http.StatusCreated, dup.StatusCode)

	// The listing returns the name.
	w := httptest.NewRecorder()
	srv.GetAllExpectationsHandler(w, httptest.NewRequest(http.MethodGet, "/api/expectations", nil))
	var raw []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	require.Len(t, raw, 2)
	require.Equal(t, "charge-declined", raw[0]["name"])
	require.Equal(t, "charge-declined", raw[1]["name"])

	// An unnamed expectation omits the field.
	unnamed := postExpectation(srv, `{"method":"GET","path":"/unnamed","status":200,"mock":"ok"}`)
	defer func() { _ = unnamed.Body.Close() }()
	require.Equal(t, http.StatusCreated, unnamed.StatusCode)
	w = httptest.NewRecorder()
	srv.GetAllExpectationsHandler(w, httptest.NewRequest(http.MethodGet, "/api/expectations", nil))
	raw = nil
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	require.Len(t, raw, 3)
	require.NotContains(t, raw[2], "name")

	// PUT updates the name.
	id := store.DumpAvailableExpectations()[0].ID.String()
	updated := putExpectation(srv, id, `{"method":"GET","path":"/named","name":"renamed","status":200,"mock":"ok"}`)
	defer func() { _ = updated.Body.Close() }()
	require.Equal(t, http.StatusOK, updated.StatusCode)
	require.Equal(t, "renamed", store.DumpAvailableExpectations()[0].Name)

	// PUT /api/expectations accepts name in the array (the export format).
	replaceBody := `[{"method":"GET","path":"/r","name":"replaced","status":200,"mock":"ok"}]`
	req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(replaceBody))
	rw := httptest.NewRecorder()
	srv.ReplaceExpectationsHandler(rw, req)
	require.Equal(t, http.StatusOK, rw.Result().StatusCode)
	replaced := store.DumpAvailableExpectations()
	require.Len(t, replaced, 1)
	require.Equal(t, "replaced", replaced[0].Name)
}

func TestServer_TimesValidation(t *testing.T) {
	for _, payload := range []string{
		`{"method":"GET","path":"/t","mock":"ok","times":0}`,
		`{"method":"GET","path":"/t","mock":"ok","times":-1}`,
	} {
		store := expectations.NewStore()
		srv := &Server{store: store}
		requireBadRequest(t, postExpectation(srv, payload), "times must be at least 1")
		require.Empty(t, store.DumpAvailableExpectations())
	}
}

func TestServer_AddExpectationHandler_CallerSuppliedID(t *testing.T) {
	t.Run("Creates under the supplied ID and reports it", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		id := uuid.NewString()

		resp := postExpectation(srv, `{"id":"`+id+`","method":"GET","path":"/x","status":200,"mock":"ok"}`)
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		var body map[string]string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Equal(t, id, body["id"])

		stored, err := store.GetExpectation(id)
		require.NoError(t, err)
		require.NotNil(t, stored)
	})

	t.Run("Upserts an existing ID with 200", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}
		id := uuid.NewString()

		created := postExpectation(srv, `{"id":"`+id+`","method":"GET","path":"/old","status":200,"mock":"ok"}`)
		require.Equal(t, http.StatusCreated, created.StatusCode)
		require.NoError(t, created.Body.Close())

		stored, err := store.GetExpectation(id)
		require.NoError(t, err)
		store.RecordMatch(stored, nil)

		resp := postExpectation(srv, `{"id":"`+id+`","method":"POST","path":"/new","status":201,"mock":"ok"}`)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var body map[string]string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Equal(t, id, body["id"])

		exps := store.DumpAvailableExpectations()
		require.Len(t, exps, 1)
		require.Equal(t, "/new", *exps[0].Path)
		require.Zero(t, exps[0].MatchedCount)
	})

	t.Run("Rejects an unparseable ID", func(t *testing.T) {
		store := expectations.NewStore()
		srv := &Server{store: store}

		requireBadRequest(t, postExpectation(srv, `{"id":"not-a-uuid","method":"GET","path":"/x","status":200,"mock":"ok"}`), "Invalid request body")
		require.Empty(t, store.DumpAvailableExpectations())
	})
}

func TestServer_MatchedCountNotAcceptedOnCreate(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	// The listing carries matched_count so an export can be reposted as-is,
	// but a freshly created expectation always starts at zero.
	created := postExpectation(srv, `{"method":"GET","path":"/t","status":200,"mock":"ok","matched_count":5}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)
	require.Zero(t, store.DumpAvailableExpectations()[0].MatchedCount)
}

func TestServer_ExpectationTimes(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	created := postExpectation(srv, `{"method":"GET","path":"/t","status":200,"mock":"ok"}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)

	limited := postExpectation(srv, `{"method":"GET","path":"/t","status":500,"mock":"boom","times":1}`)
	defer func() { _ = limited.Body.Close() }()
	require.Equal(t, http.StatusCreated, limited.StatusCode)

	// The capped expectation answers first.
	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/t", nil))
	require.Equal(t, http.StatusInternalServerError, rr.Result().StatusCode)
	require.Equal(t, "boom", rr.Body.String())

	// Both stay listed, each with its matched count; the cap is visible too.
	w := httptest.NewRecorder()
	srv.GetAllExpectationsHandler(w, httptest.NewRequest(http.MethodGet, "/api/expectations", nil))
	var raw []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	require.Len(t, raw, 2)
	require.EqualValues(t, 0, raw[0]["matched_count"])
	require.EqualValues(t, 1, raw[1]["matched_count"])
	require.EqualValues(t, 1, raw[1]["times"])
	require.NotContains(t, raw[0], "times")
}

func TestServer_ReplaceExpectationsRestartsTimes(t *testing.T) {
	store := expectations.NewStore()
	srv := &Server{store: store}

	created := postExpectation(srv, `{"method":"GET","path":"/t","status":500,"mock":"boom","times":1}`)
	defer func() { _ = created.Body.Close() }()
	require.Equal(t, http.StatusCreated, created.StatusCode)

	rr := httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/t", nil))
	require.Equal(t, http.StatusInternalServerError, rr.Result().StatusCode)

	rr = httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/t", nil))
	require.Equal(t, http.StatusNotFound, rr.Result().StatusCode)

	req := httptest.NewRequest(http.MethodPut, "/api/expectations", bytes.NewBufferString(`[{"method":"GET","path":"/t","status":500,"mock":"boom","times":1}]`))
	w := httptest.NewRecorder()
	srv.ReplaceExpectationsHandler(w, req)
	require.Equal(t, http.StatusOK, w.Result().StatusCode)

	rr = httptest.NewRecorder()
	srv.ServeMocks(rr, httptest.NewRequest(http.MethodGet, "/t", nil))
	require.Equal(t, http.StatusInternalServerError, rr.Result().StatusCode)
	require.Equal(t, "boom", rr.Body.String())
}
