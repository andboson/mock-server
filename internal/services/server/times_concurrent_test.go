package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/require"
)

// fireConcurrently sends n GET requests for path at once and counts the responses by "status body".
func fireConcurrently(t *testing.T, srv *Server, path string, n int) map[string]int {
	t.Helper()

	ts := httptest.NewServer(srv.server.Handler)
	defer ts.Close()

	results := make(chan string, n)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for range n {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+path, nil)
		require.NoError(t, err)

		wg.Go(func() {
			<-start

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				results <- err.Error()

				return
			}
			defer func() { _ = resp.Body.Close() }()

			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode == http.StatusNotFound {
				body = []byte(resp.Header.Get("X-Mock-Server"))
			}
			results <- http.StatusText(resp.StatusCode) + " " + string(body)
		})
	}
	close(start)
	wg.Wait()
	close(results)

	counts := map[string]int{}
	for r := range results {
		counts[r]++
	}

	return counts
}

func Test_ServeMocks_timesConcurrent(t *testing.T) {
	const (
		rounds   = 100 // repeated because the race is timing dependent
		requests = 40
		times    = 3
	)

	capped := func() *models.Expectation {
		return &models.Expectation{Path: new("^/x$"), MockResponse: "capped", Times: new(times)}
	}

	t.Run("requests over the cap are unmatched", func(t *testing.T) {
		for range rounds {
			store := expectations.NewStore()
			exp := capped()
			require.NoError(t, store.AddExpectation(exp))

			got := fireConcurrently(t, NewServer("", nil, store), "/x", requests)
			require.Equal(t, map[string]int{"OK capped": times, "Not Found unmatched": requests - times}, got)

			count, err := store.MatchedCount(exp.ID.String())
			require.NoError(t, err)
			require.Equal(t, times, count)
			require.Len(t, store.GetHistory(false), requests)
		}
	})

	t.Run("requests over the cap go to the older match", func(t *testing.T) {
		for range rounds {
			store := expectations.NewStore()
			older := &models.Expectation{Path: new("^/x$"), MockResponse: "older"}
			require.NoError(t, store.AddExpectation(older))
			require.NoError(t, store.AddExpectation(capped()))

			got := fireConcurrently(t, NewServer("", nil, store), "/x", requests)
			require.Equal(t, map[string]int{"OK capped": times, "OK older": requests - times}, got)

			count, err := store.MatchedCount(older.ID.String())
			require.NoError(t, err)
			require.Equal(t, requests-times, count)
		}
	})
}
