package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Client_CreateExpectation_Success(t *testing.T) {
	expectedID := "12345"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/expectation", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req ExpectationCreate
		err := json.NewDecoder(r.Body).Decode(&req)
		require.NoError(t, err)
		assert.Equal(t, "GET", req.Method)
		assert.Equal(t, 50, req.ErrorRate)
		assert.NotNil(t, req.Seed)
		assert.Equal(t, 42, *req.Seed)
		assert.Equal(t, 15, req.RetryAfter)
		assert.Equal(t, 3, req.StreamChunks)

		w.WriteHeader(http.StatusCreated)
		err = json.NewEncoder(w).Encode(ExpectationID{ID: expectedID})
		require.NoError(t, err)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	resp, err := client.CreateExpectation(context.Background(), ExpectationCreate{
		Method:       "GET",
		Path:         "/test",
		StatusCode:   503,
		ErrorRate:    50,
		Seed:         new(42),
		RetryAfter:   15,
		StreamChunks: 3,
	})

	require.NoError(t, err)
	assert.Equal(t, expectedID, resp.ID)
}

func Test_Client_CreateExpectation_WithSuppliedID(t *testing.T) {
	supplied := "11111111-1111-4111-8111-111111111111"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, supplied, req["id"])

		w.WriteHeader(http.StatusOK) // upsert
		require.NoError(t, json.NewEncoder(w).Encode(ExpectationID{ID: supplied}))
	}))
	defer server.Close()

	c := New(server.URL, nil)
	resp, err := c.CreateExpectation(t.Context(), ExpectationCreate{
		ID:     supplied,
		Method: "GET",
		Path:   "/test",
	})

	require.NoError(t, err)
	assert.Equal(t, supplied, resp.ID)
}

func Test_Client_UpdateExpectation_Success(t *testing.T) {
	expectedID := "12345"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/api/expectation/12345", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req ExpectationCreate
		err := json.NewDecoder(r.Body).Decode(&req)
		require.NoError(t, err)
		assert.Equal(t, "POST", req.Method)

		w.WriteHeader(http.StatusOK)
		err = json.NewEncoder(w).Encode(ExpectationID{ID: expectedID})
		require.NoError(t, err)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	resp, err := client.UpdateExpectation(context.Background(), expectedID, ExpectationCreate{
		Method: "POST",
		Path:   "/updated",
	})

	require.NoError(t, err)
	assert.Equal(t, expectedID, resp.ID)
}

func Test_Client_PatchExpectation_Success(t *testing.T) {
	expectedID := "12345"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/api/expectation/12345", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req ExpectationPatch
		err := json.NewDecoder(r.Body).Decode(&req)
		require.NoError(t, err)
		assert.NotNil(t, req.DelayMS)
		assert.Equal(t, 500, *req.DelayMS)
		assert.NotNil(t, req.ErrorRate)
		assert.Equal(t, 50, *req.ErrorRate)
		assert.NotNil(t, req.Seed)
		assert.Equal(t, 7, *req.Seed)
		assert.NotNil(t, req.RetryAfter)
		assert.Equal(t, 30, *req.RetryAfter)
		assert.NotNil(t, req.StreamChunks)
		assert.Equal(t, 3, *req.StreamChunks)
		assert.Nil(t, req.MockResponse) // fields left out are not sent
		assert.NotNil(t, req.Headers)   // an empty map is sent, so stored header rules can be cleared
		assert.Empty(t, *req.Headers)

		w.WriteHeader(http.StatusOK)
		err = json.NewEncoder(w).Encode(ExpectationID{ID: expectedID})
		require.NoError(t, err)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	resp, err := client.PatchExpectation(t.Context(), expectedID, ExpectationPatch{
		DelayMS:      new(500),
		ErrorRate:    new(50),
		Seed:         new(7),
		RetryAfter:   new(30),
		StreamChunks: new(3),
		Headers:      &map[string]string{},
	})

	require.NoError(t, err)
	assert.Equal(t, expectedID, resp.ID)
}

func Test_Client_CheckExpectation_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/expectation/123", r.URL.Path)

		w.WriteHeader(http.StatusOK)
		err := json.NewEncoder(w).Encode(MatchStatus{Matched: true, MatchedCount: 5})
		require.NoError(t, err)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	resp, err := client.CheckExpectation(context.Background(), "123")

	require.NoError(t, err)
	assert.True(t, resp.Matched)
	assert.Equal(t, 5, resp.MatchedCount)
}

func Test_Client_RemoveExpectation_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/api/expectation/123", r.URL.Path)

		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	err := client.RemoveExpectation(context.Background(), "123")

	require.NoError(t, err)
}

func Test_Client_GetExpectations_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/expectations", r.URL.Path)

		w.WriteHeader(http.StatusOK)
		err := json.NewEncoder(w).Encode([]Expectation{
			{ID: "1", Method: "GET"},
			{ID: "2", Method: "POST"},
		})
		require.NoError(t, err)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	resp, err := client.GetExpectations(context.Background())

	require.NoError(t, err)
	assert.Len(t, resp, 2)
	assert.Equal(t, "GET", resp[0].Method)
	assert.Equal(t, "POST", resp[1].Method)
}

func Test_Client_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	client := New(server.URL, nil)
	_, err := client.GetExpectations(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "server returned error status: 400")
}

func Test_Client_History(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/history", r.URL.Path)
		switch r.Method {
		case http.MethodGet:
			require.NoError(t, json.NewEncoder(w).Encode([]HistoryEntry{{Method: "GET", Path: "/a", Matched: true}}))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()

	c := New(server.URL, nil)
	h, err := c.GetHistory(context.Background())
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, "/a", h[0].Path)
	assert.True(t, h[0].Matched)
	require.NoError(t, c.ClearHistory(context.Background()))
}

func Test_Client_GetHistoryFiltered(t *testing.T) {
	mark := time.Now()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/history", r.URL.Path)
		q := r.URL.Query()
		assert.Equal(t, "3", q.Get("limit"))
		since, err := time.Parse(time.RFC3339, q.Get("since"))
		require.NoError(t, err)
		assert.WithinDuration(t, mark, since, time.Minute)
		require.NoError(t, json.NewEncoder(w).Encode([]HistoryEntry{{ID: 7, Method: "GET", Path: "/a"}}))
	}))
	defer server.Close()

	c := New(server.URL, nil)
	h, err := c.GetHistoryFiltered(t.Context(), HistoryFilter{Limit: 3, Since: mark})
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, int64(7), h[0].ID)
}

func Test_Client_WaitForHistory_Arrival(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/history", r.URL.Path)
		assert.Equal(t, "10s", r.URL.Query().Get("wait"))
		assert.Equal(t, "2026-12-16T00:00:00Z", r.URL.Query().Get("since"))

		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode([]HistoryEntry{{Method: "POST", Path: "/hook"}}))
	}))
	defer server.Close()

	mark := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	res, err := New(server.URL, nil).WaitForHistory(t.Context(), HistoryFilter{Since: mark}, 10*time.Second)

	require.NoError(t, err)
	assert.False(t, res.TimedOut)
	require.Len(t, res.Entries, 1)
	assert.Equal(t, "/hook", res.Entries[0].Path)
}

func Test_Client_WaitForHistory_TimeoutIsNotAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mock-Server", "timed-out")
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode([]HistoryEntry{}))
	}))
	defer server.Close()

	res, err := New(server.URL, nil).WaitForHistory(t.Context(), HistoryFilter{}, 500*time.Millisecond)

	require.NoError(t, err)
	assert.True(t, res.TimedOut)
	assert.Empty(t, res.Entries, "the empty entries confirm the absence")
}

func Test_Client_WaitForHistory_InvalidArgs(t *testing.T) {
	c := New("http://127.0.0.1:1", nil) // nothing listens; the args are rejected before any request

	_, err := c.WaitForHistory(t.Context(), HistoryFilter{}, 0)
	require.Error(t, err)
}

func Test_Client_NameFieldsDecoded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		switch r.URL.Path {
		case "/api/expectations":
			_, _ = w.Write([]byte(`[{"id":"1","name":"charge-declined","method":"GET","status":200,"mock":"ok"}]`))
		case "/api/history":
			_, _ = w.Write([]byte(`[{"date":"2026-12-06T00:00:00Z","method":"GET","path":"/a","matched":true,"expectation_id":"1","expectation_name":"charge-declined","curl":"curl /a"}]`))
		}
	}))
	defer server.Close()

	c := New(server.URL, nil)
	exps, err := c.GetExpectations(t.Context())
	require.NoError(t, err)
	require.Len(t, exps, 1)
	assert.Equal(t, "charge-declined", exps[0].Name)

	h, err := c.GetHistory(t.Context())
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, "charge-declined", h[0].ExpectationName)
}

func Test_Client_ClearExpectations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/api/expectations", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	require.NoError(t, New(server.URL, nil).ClearExpectations(context.Background()))
}

func Test_Client_ReplaceExpectations(t *testing.T) {
	expectedIDs := []string{"id-1", "id-2"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/api/expectations", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req []ExpectationCreate
		err := json.NewDecoder(r.Body).Decode(&req)
		require.NoError(t, err)
		require.Len(t, req, 2)
		assert.Equal(t, "GET", req[0].Method)
		assert.Equal(t, "/b", req[1].Path)

		w.WriteHeader(http.StatusOK)
		err = json.NewEncoder(w).Encode(expectedIDs)
		require.NoError(t, err)
	}))
	defer server.Close()

	ids, err := New(server.URL, nil).ReplaceExpectations(t.Context(), []ExpectationCreate{
		{Method: "GET", Path: "/a", MockResponse: "a"},
		{Method: "POST", Path: "/b", MockResponse: "b"},
	})

	require.NoError(t, err)
	assert.Equal(t, expectedIDs, ids)
}

func Test_Client_ReplaceExpectations_NilSendsEmptyArray(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `[]`, string(body))

		_, err = w.Write([]byte(`[]`))
		require.NoError(t, err)
	}))
	defer server.Close()

	ids, err := New(server.URL, nil).ReplaceExpectations(t.Context(), nil)

	require.NoError(t, err)
	assert.Empty(t, ids)
}

func Test_Client_WaitForExpectation_Satisfied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/expectation/abc", r.URL.Path)
		assert.Equal(t, "10s", r.URL.Query().Get("wait"))
		assert.Equal(t, "2", r.URL.Query().Get("count"))

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(MatchStatus{Matched: true, MatchedCount: 2})
		require.NoError(t, err)
	}))
	defer server.Close()

	st, err := New(server.URL, nil).WaitForExpectation(t.Context(), "abc", 10*time.Second, 2)

	require.NoError(t, err)
	assert.True(t, st.Matched)
	assert.Equal(t, 2, st.MatchedCount)
	assert.False(t, st.TimedOut)
}

func Test_Client_WaitForExpectation_TimeoutIsNotAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mock-Server", "timed-out")
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(MatchStatus{Matched: true, MatchedCount: 1, TimedOut: true})
		require.NoError(t, err)
	}))
	defer server.Close()

	st, err := New(server.URL, nil).WaitForExpectation(t.Context(), "abc", 500*time.Millisecond, 2)

	require.NoError(t, err)
	assert.True(t, st.TimedOut)
	assert.True(t, st.Matched) // matched keeps its meaning; TimedOut tells the wait result
	assert.Equal(t, 1, st.MatchedCount)
}

func Test_Client_WaitForExpectation_InvalidArgs(t *testing.T) {
	c := New("http://127.0.0.1:1", nil) // nothing listens; the args are rejected before any request

	_, err := c.WaitForExpectation(t.Context(), "abc", 0, 1)
	require.Error(t, err)

	_, err = c.WaitForExpectation(t.Context(), "abc", time.Second, 0)
	require.Error(t, err)
}
