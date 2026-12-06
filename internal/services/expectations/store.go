package expectations

import (
	"errors"
	"fmt"
	"sync"

	"github.com/andboson/mock-server/internal/models"
)

// ErrInvalidExpectation marks errors caused by the content of an expectation,
// as opposed to failures of the store itself.
var ErrInvalidExpectation = errors.New("invalid expectation")

// Store holds the expectations and request history in memory.
// It is safe for concurrent use.
type Store struct {
	expectations []*models.Expectation
	history      []models.HistoryItem
	historyLimit int
	mu           sync.RWMutex
}

// NewStore creates a new empty Store.
func NewStore() *Store {
	return &Store{
		expectations: make([]*models.Expectation, 0),
		history:      make([]models.HistoryItem, 0),
	}
}

// prepare compiles the regexes of e and loads its file-based mock response.
func prepare(e *models.Expectation) error {
	if e.DelayMS < 0 || e.DelayMS > models.MaxDelayMS {
		return fmt.Errorf("%w: delay_ms must be between 0 and %d", ErrInvalidExpectation, models.MaxDelayMS)
	}

	if e.Times != nil && *e.Times < 1 {
		return fmt.Errorf("%w: times must be at least 1", ErrInvalidExpectation)
	}

	if err := e.Compile(); err != nil {
		return fmt.Errorf("%w: failed to compile regexp: %w", ErrInvalidExpectation, err)
	}

	if err := e.CheckMockResponse(); err != nil {
		return fmt.Errorf("%w: failed to check mock response: %w", ErrInvalidExpectation, err)
	}

	return nil
}

// AddExpectation adds a new expectation to the store.
// It compiles the expectation's regexes before adding.
func (s *Store) AddExpectation(e *models.Expectation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := prepare(e); err != nil {
		return err
	}

	e.CreateID()
	e.MatchedCount = 0 // the request body may carry matched_count; a new expectation starts at zero

	s.expectations = append(s.expectations, e)

	return nil
}

// GetExpectation returns an expectation by ID.
func (s *Store) GetExpectation(id string) (*models.Expectation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, e := range s.expectations {
		if e.ID.String() == id {
			return e, nil
		}
	}

	return nil, fmt.Errorf("expectation not found")
}

// RemoveExpectation removes an expectation by ID.
func (s *Store) RemoveExpectation(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.expectations {
		if e.ID.String() == id {
			s.expectations = append(s.expectations[:i], s.expectations[i+1:]...)
			return nil
		}
	}

	return fmt.Errorf("expectation not found")
}

// UpdateExpectation updates an existing expectation by ID.
func (s *Store) UpdateExpectation(id string, updated *models.Expectation) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.expectations {
		if e.ID.String() == id {
			if err := prepare(updated); err != nil {
				return err
			}

			// Preserve the ID and matched count
			updated.ID = e.ID
			updated.MatchedCount = e.MatchedCount

			s.expectations[i] = updated
			return nil
		}
	}

	return fmt.Errorf("expectation not found")
}

// SetHistoryLimit sets how many history items are kept (oldest dropped first). 0 means unlimited.
func (s *Store) SetHistoryLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyLimit = n
}

// AddHistory adds a recorded request to the history.
func (s *Store) AddHistory(item models.HistoryItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = append(s.history, item)
	if s.historyLimit > 0 && len(s.history) > s.historyLimit {
		s.history[0] = models.HistoryItem{}
		s.history = s.history[1:]
	}
}

// FindMatch searches for an expectation that matches the given method, path, and body.
// When several match, the most recently added wins; expectations that reached
// their times cap are skipped.
// It returns the matching expectation and true if found, otherwise an empty expectation and false.
func (s *Store) FindMatch(method, path, body string) (*models.Expectation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := len(s.expectations) - 1; i >= 0; i-- {
		e := s.expectations[i]
		if e.Times != nil && e.MatchedCount >= *e.Times {
			continue
		}
		if e.Match(method, path, body) {
			return e, true
		}
	}

	return nil, false
}

// FindNearMisses returns up to limit expectations whose method and path match but whose body does not, newest first.
func (s *Store) FindNearMisses(method, path, body string, limit int) []models.Expectation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []models.Expectation
	for i := len(s.expectations) - 1; i >= 0 && len(out) < limit; i-- {
		if e := s.expectations[i]; e.NearMiss(method, path, body) {
			out = append(out, *e)
		}
	}

	return out
}

// GetHistory returns requests history (in reverse order)
func (s *Store) GetHistory(reverse bool) []models.HistoryItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	reversed := append([]models.HistoryItem{}, s.history...)
	if !reverse {
		return reversed
	}

	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}

	return reversed
}

// DumpAvailableExpectations return available expectations
func (s *Store) DumpAvailableExpectations() []models.Expectation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	expectationsCopy := make([]models.Expectation, 0, len(s.expectations))
	for _, expectation := range s.expectations {
		cpy := *expectation
		if cpy.FileSourceOriginal != "" {
			cpy.MockResponse = cpy.FileSourceOriginal
		}
		expectationsCopy = append(expectationsCopy, cpy)
	}

	return expectationsCopy
}

// AddExpectations adds multiple expectations to the store.
func (s *Store) AddExpectations(expectations []models.Expectation) error {
	for i := range expectations {
		if err := s.AddExpectation(&expectations[i]); err != nil {
			return fmt.Errorf("failed to add expectation at index %d: %w", i, err)
		}
	}

	return nil
}

// ReplaceExpectations atomically replaces the whole set, in the given order, with
// fresh IDs and zero matched counts; IDs and matched counts in the input are
// ignored. It returns the new IDs in input order, and leaves the set untouched
// when any expectation is invalid.
func (s *Store) ReplaceExpectations(list []models.Expectation) ([]string, error) {
	prepared := make([]*models.Expectation, 0, len(list))
	ids := make([]string, 0, len(list))
	for i := range list {
		e := list[i]
		if err := prepare(&e); err != nil {
			return nil, fmt.Errorf("failed to replace expectation at index %d: %w", i, err)
		}
		e.CreateID()
		e.MatchedCount = 0
		prepared = append(prepared, &e)
		ids = append(ids, e.ID.String())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.expectations = prepared

	return ids, nil
}

// RecordMatch increments the matched count of e. Safe for concurrent use.
func (s *Store) RecordMatch(e *models.Expectation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.IncrementMatchedCount()
}

// MatchedCount returns how many requests matched the expectation with the given ID.
func (s *Store) MatchedCount(id string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.expectations {
		if e.ID.String() == id {
			return e.MatchedCount, nil
		}
	}
	return 0, fmt.Errorf("expectation not found")
}

// ClearHistory removes all recorded requests.
func (s *Store) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = make([]models.HistoryItem, 0)
}

// ClearExpectations removes all expectations (and with them their match counts).
func (s *Store) ClearExpectations() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expectations = make([]*models.Expectation, 0)
}
