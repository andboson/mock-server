package expectations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"

	"github.com/google/uuid"
)

// maxWaiters caps how many requests may block in Wait at once; the next one
// that would block gets ErrTooManyWaiters.
const maxWaiters = 64

// ErrInvalidExpectation marks errors caused by the content of an expectation,
// as opposed to failures of the store itself.
var ErrInvalidExpectation = errors.New("invalid expectation")

// ErrFileMock marks a "@..." mock sent through the API that is not the expectation's own file source.
var ErrFileMock = fmt.Errorf("%w: file-based mock responses cannot be set via the API", ErrInvalidExpectation)

var (
	// ErrExpectationNotFound marks an operation on an expectation that does not
	// exist; for waits, it also marks an expectation removed, cleared or replaced
	// while the wait ran.
	ErrExpectationNotFound = errors.New("expectation not found")
	// ErrTooManyWaiters marks a wait refused because maxWaiters are already blocked.
	ErrTooManyWaiters = errors.New("too many waiters")
)

// Store holds the expectations and request history in memory.
// It is safe for concurrent use.
type Store struct {
	expectations []*models.Expectation
	history      []models.HistoryItem
	historyLimit int
	nextID       int64         // id assigned to the next recorded history item; never reset
	waiting      int           // waiters currently blocked in Wait; guarded by mu
	changed      chan struct{} // closed and recreated on changes that may release a waiter; guarded by mu
	mu           sync.RWMutex
}

// NewStore creates a new empty Store.
func NewStore() *Store {
	return &Store{
		expectations: make([]*models.Expectation, 0),
		history:      make([]models.HistoryItem, 0),
		changed:      make(chan struct{}),
	}
}

// prepare validates e and compiles its matching fields. It never reads files: a "@..." mock is plain text here.
func prepare(e *models.Expectation) error {
	if e.DelayMS < 0 || e.DelayMS > models.MaxDelayMS {
		return fmt.Errorf("%w: delay_ms must be between 0 and %d", ErrInvalidExpectation, models.MaxDelayMS)
	}

	if e.Times != nil && *e.Times < 1 {
		return fmt.Errorf("%w: times must be at least 1", ErrInvalidExpectation)
	}

	if e.ErrorRate < 0 || e.ErrorRate > 100 {
		return fmt.Errorf("%w: error_rate must be between 0 and 100", ErrInvalidExpectation)
	}
	if e.ErrorRate > 0 && (e.StatusCode == 0 || (e.StatusCode >= 200 && e.StatusCode < 300)) {
		return fmt.Errorf("%w: error_rate requires a non-2xx status", ErrInvalidExpectation)
	}
	if e.RetryAfter < 0 {
		return fmt.Errorf("%w: retry_after must not be negative", ErrInvalidExpectation)
	}
	if e.RetryAfter > 0 && e.StatusCode != 503 {
		return fmt.Errorf("%w: retry_after requires status 503", ErrInvalidExpectation)
	}
	if e.StreamChunks < 0 || e.StreamChunks > 1000 {
		return fmt.Errorf("%w: stream_chunks must be between 0 and 1000", ErrInvalidExpectation)
	}
	e.RefreshFault()

	if err := e.Compile(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExpectation, err)
	}

	return nil
}

// AddExpectation adds a new expectation to the store.
// It compiles the expectation's regexes before adding. A non-zero ID is
// honored: an expectation with that ID is replaced in place (upsert); an
// empty ID gets a fresh one.
func (s *Store) AddExpectation(e *models.Expectation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := prepare(e); err != nil {
		return err
	}

	e.MatchedCount = 0 // the request body may carry matched_count; a new expectation starts at zero

	if e.ID != uuid.Nil {
		for i, existing := range s.expectations {
			if existing.ID == e.ID {
				s.expectations[i] = e

				return nil
			}
		}
	} else {
		e.CreateID()
	}

	s.expectations = append(s.expectations, e)

	return nil
}

// GetExpectation returns an expectation by ID.
func (s *Store) GetExpectation(id string) (*models.Expectation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	e, ok := s.findByID(id)
	if !ok {
		return nil, ErrExpectationNotFound
	}
	return e, nil
}

// findByID looks the expectation up; callers must hold at least s.mu.RLock.
func (s *Store) findByID(id string) (*models.Expectation, bool) {
	for _, e := range s.expectations {
		if e.ID.String() == id {
			return e, true
		}
	}
	return nil, false
}

// RemoveExpectation removes an expectation by ID.
func (s *Store) RemoveExpectation(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.expectations {
		if e.ID.String() == id {
			s.expectations = append(s.expectations[:i], s.expectations[i+1:]...)
			s.signalChangedLocked()
			return nil
		}
	}

	return ErrExpectationNotFound
}

// UpdateExpectation updates an existing expectation by ID.
func (s *Store) UpdateExpectation(id string, updated *models.Expectation) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.expectations {
		if e.ID.String() == id {
			if strings.HasPrefix(updated.MockResponse, "@") {
				if e.FileSourceOriginal != updated.MockResponse {
					return ErrFileMock
				}
				updated.FileSourceOriginal, updated.MockResponse = e.FileSourceOriginal, e.MockResponse // content loaded at startup
			}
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

	return ErrExpectationNotFound
}

// PatchExpectation merges the supplied fields of patch into the expectation
// with the given ID, preserving its ID and matched count. The merged
// expectation is validated like UpdateExpectation's.
func (s *Store) PatchExpectation(id string, patch *models.ExpectationPatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.expectations {
		if e.ID.String() == id {
			merged := *e // copies the ID and matched count, which ApplyTo leaves alone
			patch.ApplyTo(&merged)
			if m := patch.MockResponse; m != nil && strings.HasPrefix(*m, "@") {
				if e.FileSourceOriginal != *m {
					return ErrFileMock
				}
				merged.FileSourceOriginal, merged.MockResponse = e.FileSourceOriginal, e.MockResponse // content loaded at startup
			}
			if err := prepare(&merged); err != nil {
				return err
			}

			s.expectations[i] = &merged
			return nil
		}
	}

	return ErrExpectationNotFound
}

// SetHistoryLimit sets how many history items are kept (oldest dropped first). 0 means unlimited.
func (s *Store) SetHistoryLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyLimit = n
}

// AddHistory adds a recorded request to the history and signals waiters.
func (s *Store) AddHistory(item models.HistoryItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendHistoryLocked(item)
	s.signalChangedLocked()
}

// appendHistoryLocked appends item, dropping the oldest past the limit.
// Callers must hold s.mu.
func (s *Store) appendHistoryLocked(item models.HistoryItem) {
	s.nextID++
	item.ID = s.nextID
	s.history = append(s.history, item)
	if s.historyLimit > 0 && len(s.history) > s.historyLimit {
		s.history[0] = models.HistoryItem{}
		s.history = s.history[1:]
	}
}

// Match picks the newest matching expectation still under its times cap and records the match on it and in item.
// One lock covers it all, so concurrent requests cannot exceed the cap and a released waiter can read the history entry.
// ponytail: mock requests match one at a time; lock per expectation if that ever limits throughput.
func (s *Store) Match(method, path, body string, headers http.Header, item *models.HistoryItem) (*models.Expectation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := len(s.expectations) - 1; i >= 0; i-- {
		e := s.expectations[i]
		if e.Times != nil && e.MatchedCount >= *e.Times {
			continue
		}
		if !e.Match(method, path, body, headers) {
			continue
		}

		if item != nil {
			item.MockMatched = true
			item.BodyMock = e.MockResponse
			item.ExpectationID = e.ID.String()
			item.ExpectationName = e.Name
		}
		s.recordMatchLocked(e, item)

		return e, true
	}

	return nil, false
}

// FindNearMisses returns up to limit expectations whose method and path match
// but whose body or headers do not, newest first.
func (s *Store) FindNearMisses(method, path, body string, headers http.Header, limit int) []models.Expectation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []models.Expectation
	for i := len(s.expectations) - 1; i >= 0 && len(out) < limit; i-- {
		if e := s.expectations[i]; e.NearMiss(method, path, body, headers) {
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

// GetHistoryFiltered returns history entries recorded strictly after since
// (zero time: all of them), capped to the newest limit entries (limit <= 0:
// all), oldest first.
func (s *Store) GetHistoryFiltered(since time.Time, limit int) []models.HistoryItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := s.historyAfter(since)
	if limit > 0 && len(items) > limit {
		items = items[len(items)-limit:]
	}
	return items
}

// historyAfter returns a copy of the entries of s.history recorded strictly
// after since (zero time: all of them), oldest first.
// Callers must hold at least s.mu.RLock.
func (s *Store) historyAfter(since time.Time) []models.HistoryItem {
	items := s.history
	if !since.IsZero() {
		for len(items) > 0 && !items[0].Date.After(since) {
			items = items[1:]
		}
	}
	out := make([]models.HistoryItem, len(items))
	copy(out, items)
	return out
}

// historyState reports the entries recorded strictly after since and the
// channel to wait on next, read under the same lock as the entries, so no
// signal can slip between them.
func (s *Store) historyState(since time.Time) (items []models.HistoryItem, arrived bool, changed <-chan struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items = s.historyAfter(since)
	return items, len(items) > 0, s.changed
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
	s.signalChangedLocked()

	return ids, nil
}

// RecordMatch records that e answered a request that did not go through Match:
// it counts the match, appends item to the history and signals waiters under a
// single lock. A nil item (the history entry could not be built) still counts
// and signals.
func (s *Store) RecordMatch(e *models.Expectation, item *models.HistoryItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// e may be a stale pointer: Patch/Update replace the stored expectation, so count on the current one.
	cur, _ := s.findByID(e.ID.String())
	s.recordMatchLocked(cur, item)
}

// recordMatchLocked counts a match on e (nil when e is gone), appends item and
// signals waiters. Callers must hold s.mu.
func (s *Store) recordMatchLocked(e *models.Expectation, item *models.HistoryItem) {
	if e != nil {
		e.IncrementMatchedCount()
	}
	if item != nil {
		s.appendHistoryLocked(*item)
	}
	s.signalChangedLocked()
}

// MatchedCount returns how many requests matched the expectation with the given ID.
func (s *Store) MatchedCount(id string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.findByID(id)
	if !ok {
		return 0, ErrExpectationNotFound
	}
	return e.MatchedCount, nil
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
	s.signalChangedLocked()
}

// Wait blocks until the expectation with the given ID has matched at least
// count times in total, or the wait gives up: timeout elapses, ctx is
// cancelled (the caller disconnected) or shutdown fires. At most maxWaiters
// waiters block at once; a wait that can be answered at once is neither
// counted nor refused.
//
// It returns the matched count and whether count was reached. Giving up
// without reaching it yields satisfied=false and a nil error (or
// ErrExpectationNotFound if the expectation is gone); a full waiter list
// yields ErrTooManyWaiters without blocking.
func (s *Store) Wait(ctx context.Context, id string, count int, timeout time.Duration, shutdown <-chan struct{}) (matchedCount int, satisfied bool, err error) {
	s.mu.Lock()
	e, ok := s.findByID(id)
	if !ok {
		s.mu.Unlock()
		return 0, false, ErrExpectationNotFound
	}
	if e.MatchedCount >= count {
		matchedCount = e.MatchedCount
		satisfied = true
		s.mu.Unlock()
		return
	}
	if s.waiting >= maxWaiters {
		s.mu.Unlock()
		return 0, false, ErrTooManyWaiters
	}
	s.waiting++
	var changed <-chan struct{} = s.changed
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.waiting--
		s.mu.Unlock()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-changed:
			c, met, found, next := s.waitState(id, count)
			if !found {
				return 0, false, ErrExpectationNotFound
			}
			if met {
				return c, true, nil
			}
			changed = next
		case <-timer.C:
			return s.giveUpState(id, count)
		case <-ctx.Done():
			return s.giveUpState(id, count)
		case <-shutdown:
			return s.giveUpState(id, count)
		}
	}
}

// giveUpState re-checks once before a wait gives up: a match may have landed concurrently.
func (s *Store) giveUpState(id string, count int) (matchedCount int, satisfied bool, err error) {
	matchedCount, satisfied, found, _ := s.waitState(id, count)
	if !found {
		return 0, false, ErrExpectationNotFound
	}
	return
}

// waitState reports the matched count of the expectation with the given ID
// and whether it reached count; found is false when the expectation is gone.
// changed is the channel to wait on next, read under the same lock as the count.
func (s *Store) waitState(id string, count int) (matchedCount int, met bool, found bool, changed <-chan struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.findByID(id)
	if !ok {
		return 0, false, false, nil
	}
	// changed is read under the same lock as the count, so no signal can slip between them.
	return e.MatchedCount, e.MatchedCount >= count, true, s.changed
}

// WaitForHistory blocks until a history entry recorded strictly after since
// exists, or the wait gives up: timeout elapses, ctx is cancelled (the caller
// disconnected) or shutdown fires. At most maxWaiters waiters block at once;
// a wait that can be answered at once is neither counted nor refused.
//
// It returns the entries recorded strictly after since, oldest first, and
// whether any arrived. Giving up without one yields arrived=false and the
// entries recorded so far (possibly none); a full waiter list yields
// ErrTooManyWaiters without blocking.
func (s *Store) WaitForHistory(ctx context.Context, since time.Time, timeout time.Duration, shutdown <-chan struct{}) ([]models.HistoryItem, bool, error) {
	s.mu.Lock()
	if items := s.historyAfter(since); len(items) > 0 {
		s.mu.Unlock()
		return items, true, nil
	}
	if s.waiting >= maxWaiters {
		s.mu.Unlock()
		return nil, false, ErrTooManyWaiters
	}
	s.waiting++
	var changed <-chan struct{} = s.changed
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.waiting--
		s.mu.Unlock()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-changed:
			items, arrived, next := s.historyState(since)
			if arrived {
				return items, true, nil
			}
			changed = next
		case <-timer.C:
			// Re-check once before giving up: an entry may have landed concurrently.
			items, arrived, _ := s.historyState(since)
			return items, arrived, nil
		case <-ctx.Done():
			items, arrived, _ := s.historyState(since)
			return items, arrived, nil
		case <-shutdown:
			items, arrived, _ := s.historyState(since)
			return items, arrived, nil
		}
	}
}

// Waiting returns how many waiters are currently blocked in Wait or WaitForHistory (they share one cap).
func (s *Store) Waiting() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.waiting
}

// signalChangedLocked wakes every waiter: the channel is closed and recreated,
// so waiters holding the old one wake up and re-read s.changed.
// Callers must hold s.mu.
func (s *Store) signalChangedLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}
