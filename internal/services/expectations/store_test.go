package expectations

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Helper function to create string pointer
func strPtr(s string) *string {
	return &s
}

func TestNewStore(t *testing.T) {
	s := NewStore()
	require.NotNil(t, s)
	require.Empty(t, s.DumpAvailableExpectations())
	require.Empty(t, s.GetHistory(false))
}

func TestStore_AddExpectation(t *testing.T) {
	tests := []struct {
		name        string
		expectation models.Expectation
		wantErr     bool
	}{
		{
			name: "Valid simple expectation",
			expectation: models.Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("/api/test"),
			},
			wantErr: false,
		},
		{
			name: "Valid regex expectation",
			expectation: models.Expectation{
				Method: strPtr("POST"),
				Path:   strPtr("/api/users/\\d+"),
			},
			wantErr: false,
		},
		{
			name: "Invalid path regex",
			expectation: models.Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("/api/["),
			},
			wantErr: true,
		},
		{
			name: "Valid times cap",
			expectation: models.Expectation{
				Method: new("GET"),
				Path:   new("/limited"),
				Times:  new(2),
			},
			wantErr: false,
		},
		{
			name: "Zero times",
			expectation: models.Expectation{
				Method: new("GET"),
				Path:   new("/zero-times"),
				Times:  new(0),
			},
			wantErr: true,
		},
		{
			name: "Negative times",
			expectation: models.Expectation{
				Method: new("GET"),
				Path:   new("/negative-times"),
				Times:  new(-1),
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewStore()
			err := s.AddExpectation(&tt.expectation)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				exps := s.DumpAvailableExpectations()
				require.Len(t, exps, 1)
				require.Equal(t, tt.expectation.Path, exps[0].Path)
			}
		})
	}
}

func TestStore_AddExpectation_CallerSuppliedID(t *testing.T) {
	t.Run("Uses the supplied ID", func(t *testing.T) {
		s := NewStore()
		id := uuid.New()
		require.NoError(t, s.AddExpectation(&models.Expectation{
			ID:     id,
			Method: strPtr("GET"),
			Path:   strPtr("/x"),
		}))

		got, err := s.GetExpectation(id.String())
		require.NoError(t, err)
		require.Equal(t, id, got.ID)
	})

	t.Run("Replaces an existing expectation on collision", func(t *testing.T) {
		s := NewStore()
		id := uuid.New()
		first := &models.Expectation{ID: id, Method: strPtr("GET"), Path: strPtr("/old")}
		require.NoError(t, s.AddExpectation(first))
		s.RecordMatch(first, nil)
		s.RecordMatch(first, nil)

		require.NoError(t, s.AddExpectation(&models.Expectation{
			ID:           id,
			Method:       strPtr("POST"),
			Path:         strPtr("/new"),
			MatchedCount: 9,
		}))

		exps := s.DumpAvailableExpectations()
		require.Len(t, exps, 1)
		require.Equal(t, strPtr("/new"), exps[0].Path)
		require.Equal(t, 0, exps[0].MatchedCount)
	})
}

func TestStore_neverReadsMockFiles(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("TOP-SECRET"), 0o600))
	served := func(s *Store) string {
		e, ok := s.Match("GET", "/x", "", nil, nil)
		require.True(t, ok)

		return e.MockResponse
	}

	s := NewStore()
	exp := &models.Expectation{Path: new("^/x$"), MockResponse: "@" + secret}
	require.NoError(t, s.AddExpectation(exp))
	require.Equal(t, "@"+secret, served(s))

	require.NoError(t, s.PatchExpectation(exp.ID.String(), &models.ExpectationPatch{Name: new("renamed")}))
	require.Equal(t, "@"+secret, served(s))

	_, err := s.ReplaceExpectations([]models.Expectation{{Path: new("^/x$"), MockResponse: "@" + secret}})
	require.NoError(t, err)
	require.Equal(t, "@"+secret, served(s))
}

func TestStore_DumpShowsFileSource(t *testing.T) {
	s := NewStore()
	require.NoError(t, s.AddExpectation(&models.Expectation{MockResponse: "content", FileSourceOriginal: "@r.json"}))
	require.Equal(t, "@r.json", s.DumpAvailableExpectations()[0].MockResponse)
}

func TestStore_AddExpectations(t *testing.T) {
	s := NewStore()
	expectations := []models.Expectation{
		{Method: strPtr("GET"), Path: strPtr("/a")},
		{Method: strPtr("POST"), Path: strPtr("/b")},
	}

	err := s.AddExpectations(expectations)
	require.NoError(t, err)

	exps := s.DumpAvailableExpectations()
	require.Len(t, exps, 2)
}

func TestStore_AddExpectations_Error(t *testing.T) {
	s := NewStore()
	expectations := []models.Expectation{
		{Method: strPtr("GET"), Path: strPtr("/a")},
		{Method: strPtr("POST"), Path: strPtr("[")}, // Invalid regex
	}

	err := s.AddExpectations(expectations)
	require.Error(t, err)
}

func TestStore_Match(t *testing.T) {
	s := NewStore()
	exp1 := models.Expectation{Method: strPtr("GET"), Path: strPtr("/api/a"), MockResponse: "A"}
	exp2 := models.Expectation{Method: strPtr("POST"), Path: strPtr("/api/b"), MockResponse: "B"}
	exp3 := models.Expectation{Method: strPtr("PUT"), Path: strPtr("/api/c/\\d+"), MockResponse: "C"}

	require.NoError(t, s.AddExpectation(&exp1))
	require.NoError(t, s.AddExpectation(&exp2))
	require.NoError(t, s.AddExpectation(&exp3))

	tests := []struct {
		name      string
		method    string
		path      string
		body      string
		wantMatch bool
		wantMock  string
	}{
		{
			name:      "Match existing GET",
			method:    "GET",
			path:      "/api/a",
			wantMatch: true,
			wantMock:  "A",
		},
		{
			name:      "Match existing POST",
			method:    "POST",
			path:      "/api/b",
			wantMatch: true,
			wantMock:  "B",
		},
		{
			name:      "Match regex path",
			method:    "PUT",
			path:      "/api/c/123",
			wantMatch: true,
			wantMock:  "C",
		},
		{
			name:      "No match method",
			method:    "DELETE",
			path:      "/api/a",
			wantMatch: false,
		},
		{
			name:      "No match path",
			method:    "GET",
			path:      "/api/x",
			wantMatch: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := s.Match(tt.method, tt.path, tt.body, nil, nil)
			if tt.wantMatch {
				require.True(t, found)
				require.Equal(t, tt.wantMock, got.MockResponse)
			} else {
				require.False(t, found)
			}
		})
	}
}

func TestStore_RemoveExpectation(t *testing.T) {
	s := NewStore()
	exp := &models.Expectation{
		Method: strPtr("GET"),
		Path:   strPtr("/test"),
	}
	require.NoError(t, s.AddExpectation(exp))

	// Get ID
	storedExp, err := s.GetExpectation(exp.ID.String())
	require.NoError(t, err)
	require.NotNil(t, storedExp)

	// Remove existing
	err = s.RemoveExpectation(exp.ID.String())
	require.NoError(t, err)

	// Check it is gone
	_, err = s.GetExpectation(exp.ID.String())
	require.Error(t, err)

	// Remove non-existent
	err = s.RemoveExpectation("non-existent-id")
	require.Error(t, err)
}

func TestStore_History(t *testing.T) {
	s := NewStore()

	h1 := models.HistoryItem{Date: time.Now().Add(-2 * time.Hour), BodyOriginal: "req1"}
	h2 := models.HistoryItem{Date: time.Now().Add(-1 * time.Hour), BodyOriginal: "req2"}

	s.AddHistory(h1)
	s.AddHistory(h2)

	// Test GetHistory without reverse
	history := s.GetHistory(false)
	require.Len(t, history, 2)
	require.Equal(t, "req1", history[0].BodyOriginal)
	require.Equal(t, "req2", history[1].BodyOriginal)

	// Test GetHistory with reverse
	historyRev := s.GetHistory(true)
	require.Len(t, historyRev, 2)
	require.Equal(t, "req2", historyRev[0].BodyOriginal)
	require.Equal(t, "req1", historyRev[1].BodyOriginal)
}

func TestStore_Concurrency(t *testing.T) {
	s := NewStore()
	exp := models.Expectation{Method: strPtr("GET"), Path: strPtr("/test")}
	require.NoError(t, s.AddExpectation(&exp))

	done := make(chan bool)
	go func() {
		for i := 0; i < 100; i++ {
			s.AddHistory(models.HistoryItem{})
		}
		done <- true
	}()

	go func() {
		for i := 0; i < 100; i++ {
			s.Match("GET", "/test", "", nil, nil)
		}
		done <- true
	}()

	<-done
	<-done

	require.Len(t, s.GetHistory(false), 100)
}

func TestStore_RecordMatch_Concurrent(t *testing.T) {
	s := NewStore()
	e := &models.Expectation{Method: strPtr("GET"), Path: strPtr("/x"), StatusCode: 200}
	require.NoError(t, s.AddExpectation(e))
	id := e.ID.String()

	done := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-done:
				return
			default:
				_ = s.DumpAvailableExpectations()
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				s.RecordMatch(e, nil)
			}
		}()
	}
	wg.Wait()
	close(done)
	readers.Wait()

	n, err := s.MatchedCount(id)
	require.NoError(t, err)
	require.Equal(t, 1000, n)
}

func TestStore_HistoryLimit(t *testing.T) {
	add := func(s *Store) {
		for _, b := range []string{"1", "2", "3", "4", "5"} {
			s.AddHistory(models.HistoryItem{BodyOriginal: b})
		}
	}

	s := NewStore()
	s.SetHistoryLimit(3)
	add(s)
	h := s.GetHistory(false)
	require.Len(t, h, 3)
	require.Equal(t, "3", h[0].BodyOriginal)
	require.Equal(t, "4", h[1].BodyOriginal)
	require.Equal(t, "5", h[2].BodyOriginal)

	s = NewStore()
	s.SetHistoryLimit(0)
	add(s)
	require.Len(t, s.GetHistory(false), 5)
}

func TestStore_HistorySinceBoundary(t *testing.T) {
	s := NewStore()
	since := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s.AddHistory(models.HistoryItem{BodyOriginal: "before", Date: since.Add(-time.Second)})
	s.AddHistory(models.HistoryItem{BodyOriginal: "at", Date: since})
	s.AddHistory(models.HistoryItem{BodyOriginal: "after", Date: since.Add(time.Second)})

	h := s.GetHistoryFiltered(since, 0)
	require.Len(t, h, 1, "entry recorded exactly at since must be excluded")
	require.Equal(t, "after", h[0].BodyOriginal)
}

// A slow proxied request is appended after requests that arrived later.
func TestStore_HistorySinceOutOfOrder(t *testing.T) {
	since := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := NewStore()
	for _, e := range []struct {
		body string
		date time.Time
	}{
		{"new1", since.Add(2 * time.Second)},
		{"old", since.Add(-time.Second)},
		{"at", since},
		{"new2", since.Add(time.Second)},
		{"undated", time.Time{}},
	} {
		s.AddHistory(models.HistoryItem{BodyOriginal: e.body, Date: e.date})
	}
	bodies := func(items []models.HistoryItem) []string {
		var out []string
		for _, i := range items {
			out = append(out, i.BodyOriginal)
		}
		return out
	}

	require.Equal(t, []string{"new1", "new2"}, bodies(s.GetHistoryFiltered(since, 0)))
	require.Equal(t, []string{"new1", "new2"}, bodies(s.GetHistoryFiltered(since, 2)), "limit applies after since")
	require.Equal(t, []string{"new1", "old", "at", "new2", "undated"}, bodies(s.GetHistoryFiltered(time.Time{}, 0)))

	items, arrived, err := s.WaitForHistory(t.Context(), since, time.Second, nil)
	require.NoError(t, err)
	require.True(t, arrived)
	require.Equal(t, []string{"new1", "new2"}, bodies(items))
}

func TestStore_ClearHistory(t *testing.T) {
	s := NewStore()
	s.AddHistory(models.HistoryItem{BodyOriginal: "1"})
	s.AddHistory(models.HistoryItem{BodyOriginal: "2"})
	s.ClearHistory()
	require.Empty(t, s.GetHistory(false))

	s.SetHistoryLimit(1)
	s.AddHistory(models.HistoryItem{BodyOriginal: "3"})
	s.AddHistory(models.HistoryItem{BodyOriginal: "4"})
	require.Len(t, s.GetHistory(false), 1)
}

func TestStore_ClearExpectations(t *testing.T) {
	s := NewStore()
	p := "/x"
	require.NoError(t, s.AddExpectation(&models.Expectation{Path: &p}))
	require.NoError(t, s.AddExpectation(&models.Expectation{Path: &p}))
	_, ok := s.Match("GET", "/x", "", nil, nil)
	require.True(t, ok)

	s.ClearExpectations()
	require.Empty(t, s.DumpAvailableExpectations())
	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.False(t, ok)
}

func TestStore_HistoryConcurrentAtLimit(t *testing.T) {
	s := NewStore()
	s.SetHistoryLimit(3)
	for i := 0; i < 3; i++ {
		s.AddHistory(models.HistoryItem{})
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			s.AddHistory(models.HistoryItem{BodyMock: "x"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			for _, h := range s.GetHistory(false) {
				_ = h.BodyMock
			}
		}
	}()
	wg.Wait()
}

func Test_RecordMatch_removedExpectation(t *testing.T) {
	s := NewStore()
	e := &models.Expectation{Path: new("/x")}
	require.NoError(t, s.AddExpectation(e))
	require.NoError(t, s.RemoveExpectation(e.ID.String()))

	s.RecordMatch(e, &models.HistoryItem{})

	require.Len(t, s.GetHistory(false), 1)
}

func TestStore_Match_NewestWins(t *testing.T) {
	broad := &models.Expectation{Method: strPtr("GET"), Path: strPtr("/api/.*"), MockResponse: "broad"}
	specific := &models.Expectation{Method: strPtr("GET"), Path: strPtr("/api/users"), MockResponse: "specific"}

	s := NewStore()
	require.NoError(t, s.AddExpectation(broad))
	require.NoError(t, s.AddExpectation(specific))

	got, ok := s.Match("GET", "/api/users", "", nil, nil)
	require.True(t, ok)
	require.Equal(t, "specific", got.MockResponse)

	// updating the older expectation keeps its position, so the newer one still wins
	require.NoError(t, s.UpdateExpectation(broad.ID.String(), &models.Expectation{
		Method: strPtr("GET"), Path: strPtr("/api/.*"), MockResponse: "broad-updated",
	}))
	got, ok = s.Match("GET", "/api/users", "", nil, nil)
	require.True(t, ok)
	require.Equal(t, "specific", got.MockResponse)
}

func TestStore_Match_Times(t *testing.T) {
	t.Run("Exhausted expectation falls through to the next newest", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "ok"}))
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "boom", Times: new(2)}))

		for range 2 {
			got, ok := s.Match("GET", "/x", "", nil, nil)
			require.True(t, ok)
			require.Equal(t, "boom", got.MockResponse)
		}

		got, ok := s.Match("GET", "/x", "", nil, nil)
		require.True(t, ok)
		require.Equal(t, "ok", got.MockResponse)
	})

	t.Run("Exhausted without a lower match finds nothing", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(1)}))

		_, ok := s.Match("GET", "/x", "", nil, nil)
		require.True(t, ok)

		_, ok = s.Match("GET", "/x", "", nil, nil)
		require.False(t, ok)
	})

	t.Run("Nil times matches indefinitely", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x")}))

		for range 5 {
			_, ok := s.Match("GET", "/x", "", nil, nil)
			require.True(t, ok)
		}
	})

	t.Run("Exhausted expectation stays listed with its count", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(1)}))

		_, ok := s.Match("GET", "/x", "", nil, nil)
		require.True(t, ok)

		listed := s.DumpAvailableExpectations()
		require.Len(t, listed, 1)
		require.Equal(t, 1, listed[0].MatchedCount)
	})
}

func TestStore_UpdateExpectation_TimesRaiseReEnables(t *testing.T) {
	s := NewStore()
	require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(1)}))

	got, ok := s.Match("GET", "/x", "", nil, nil)
	require.True(t, ok)

	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.False(t, ok)

	// the update keeps the matched count, so the raised cap allows one more match
	require.NoError(t, s.UpdateExpectation(got.ID.String(), &models.Expectation{
		Method: new("GET"), Path: new("/x"), Times: new(2),
	}))

	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.True(t, ok)

	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.False(t, ok)
}

func TestStore_ReplaceExpectations_TimesRestarts(t *testing.T) {
	s := NewStore()
	require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(1)}))

	_, ok := s.Match("GET", "/x", "", nil, nil)
	require.True(t, ok)

	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.False(t, ok)

	_, err := s.ReplaceExpectations([]models.Expectation{
		{Method: new("GET"), Path: new("/x"), Times: new(1)},
	})
	require.NoError(t, err)

	_, ok = s.Match("GET", "/x", "", nil, nil)
	require.True(t, ok) // the fresh set starts the cap from zero again
}

func TestStore_AddExpectations_InvalidTimes(t *testing.T) {
	s := NewStore()
	err := s.AddExpectations([]models.Expectation{
		{Method: new("GET"), Path: new("/x"), Times: new(0)},
	})
	require.ErrorIs(t, err, ErrInvalidExpectation)
	require.Empty(t, s.DumpAvailableExpectations())
}

func TestStore_FindNearMisses_NewestFirst(t *testing.T) {
	s := NewStore()
	for _, body := range []string{"a", "b", "c"} {
		require.NoError(t, s.AddExpectation(&models.Expectation{
			Method: strPtr("POST"), Path: strPtr("/x"), Request: strPtr(body), MockResponse: body,
		}))
	}

	got := s.FindNearMisses("POST", "/x", "zzz", nil, 2)
	require.Len(t, got, 2)
	require.Equal(t, "c", got[0].MockResponse)
	require.Equal(t, "b", got[1].MockResponse)
}

func TestStore_DumpAvailableExpectations_InsertionOrder(t *testing.T) {
	s := NewStore()
	for _, p := range []string{"/1", "/2"} {
		require.NoError(t, s.AddExpectation(&models.Expectation{Path: strPtr(p)}))
	}

	got := s.DumpAvailableExpectations()
	require.Equal(t, "/1", *got[0].Path)
	require.Equal(t, "/2", *got[1].Path)
}

func TestStore_ReplaceExpectations(t *testing.T) {
	t.Run("Replaces the set with fresh IDs in order", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: strPtr("GET"), Path: strPtr("/old")}))

		ids, err := s.ReplaceExpectations([]models.Expectation{
			{Method: strPtr("GET"), Path: strPtr("/a"), MockResponse: "a"},
			{Method: strPtr("POST"), Path: strPtr("/b"), MockResponse: "b"},
		})
		require.NoError(t, err)
		require.Len(t, ids, 2)

		got := s.DumpAvailableExpectations()
		require.Len(t, got, 2)
		require.Equal(t, "/a", *got[0].Path)
		require.Equal(t, "/b", *got[1].Path)
		require.Equal(t, ids[0], got[0].ID.String())
		require.Equal(t, ids[1], got[1].ID.String())
		require.NotEqual(t, uuid.Nil, got[0].ID)
		require.Zero(t, got[0].MatchedCount)
	})

	t.Run("Invalid element leaves the set untouched", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: strPtr("GET"), Path: strPtr("/old")}))

		_, err := s.ReplaceExpectations([]models.Expectation{
			{Method: strPtr("GET"), Path: strPtr("/a")},
			{Method: strPtr("GET"), Path: strPtr("/[")},
		})
		require.ErrorIs(t, err, ErrInvalidExpectation)

		got := s.DumpAvailableExpectations()
		require.Len(t, got, 1)
		require.Equal(t, "/old", *got[0].Path)
	})
}

func TestStore_PatchExpectation_MergesSuppliedFields(t *testing.T) {
	t.Run("Omitted fields keep their stored values", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{
			Name: "happy", Times: new(5), DelayMS: 200, Method: new("GET"), Path: new("/x"), MockResponse: "ok",
		}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		_, ok := s.Match("GET", "/x", "", nil, nil)
		require.True(t, ok)

		require.NoError(t, s.PatchExpectation(id, &models.ExpectationPatch{MockResponse: new("slow")}))

		got, err := s.GetExpectation(id)
		require.NoError(t, err)
		require.Equal(t, "happy", got.Name)
		require.Equal(t, 5, *got.Times)
		require.Equal(t, 200, got.DelayMS)
		require.Equal(t, "slow", got.MockResponse)
		require.Equal(t, 1, got.MatchedCount) // preserved through the patch
	})

	t.Run("A match found before the patch still counts after it", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "ok"}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		found, err := s.GetExpectation(id)
		require.NoError(t, err)
		require.NoError(t, s.PatchExpectation(id, &models.ExpectationPatch{DelayMS: new(10)}))
		s.RecordMatch(found, nil)

		n, err := s.MatchedCount(id)
		require.NoError(t, err)
		require.Equal(t, 1, n)
	})

	t.Run("Supplied matcher fields replace the stored ones", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "ok"}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		require.NoError(t, s.PatchExpectation(id, &models.ExpectationPatch{Path: new("/y")}))

		_, ok := s.Match("GET", "/x", "", nil, nil)
		require.False(t, ok)
		got, ok := s.Match("GET", "/y", "", nil, nil)
		require.True(t, ok)
		require.Equal(t, id, got.ID.String())
	})

	t.Run("A patch omitting the matcher fields keeps matching", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Request: new("hel"), MockResponse: "ok"}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		require.NoError(t, s.PatchExpectation(id, &models.ExpectationPatch{DelayMS: new(10)}))

		got, ok := s.Match("GET", "/x", "say hello", nil, nil)
		require.True(t, ok)
		require.Equal(t, id, got.ID.String())
		_, ok = s.Match("GET", "/x", "bye", nil, nil)
		require.False(t, ok)
	})

	t.Run("Invalid merge is rejected and leaves the expectation untouched", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), Times: new(2), MockResponse: "ok"}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		err := s.PatchExpectation(id, &models.ExpectationPatch{Times: new(0)})
		require.ErrorIs(t, err, ErrInvalidExpectation)

		got := s.DumpAvailableExpectations()[0]
		require.Equal(t, 2, *got.Times)
	})

	t.Run("A different @file source is rejected under the store lock", func(t *testing.T) {
		s := NewStore()
		require.NoError(t, s.AddExpectation(&models.Expectation{Method: new("GET"), Path: new("/x"), MockResponse: "ok"}))
		id := s.DumpAvailableExpectations()[0].ID.String()

		err := s.PatchExpectation(id, &models.ExpectationPatch{MockResponse: new("@/etc/hostname")})
		require.ErrorIs(t, err, ErrInvalidExpectation)
		require.Equal(t, "ok", s.DumpAvailableExpectations()[0].MockResponse)
	})

	t.Run("Missing expectation", func(t *testing.T) {
		s := NewStore()
		require.ErrorIs(t, s.PatchExpectation("missing", &models.ExpectationPatch{}), ErrExpectationNotFound)
	})
}

func TestStore_WaitForHistoryStaysBlockedOnOldEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		since := time.Now()
		s := NewStore()
		go func() {
			time.Sleep(time.Millisecond)
			s.AddHistory(models.HistoryItem{Date: since.Add(-time.Second)})
		}()

		items, arrived, err := s.WaitForHistory(t.Context(), since, time.Second, nil)
		require.NoError(t, err)
		require.False(t, arrived)
		require.Empty(t, items)
	})
}
