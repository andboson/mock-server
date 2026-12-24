package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/google/uuid"
)

const errFileMock = "file-based mock responses cannot be set via the API"

var (
	errNotObject    = errors.New("expected a JSON object")
	errTrailingData = errors.New("unexpected data after the JSON value")
)

// decodeStrict decodes the request body into v, rejecting unknown fields, data after the value and a body over the limit.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) error {
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}

	// The decoder returns io.ErrUnexpectedEOF for both truncated JSON and a cut connection, so read the rest directly.
	rest := io.MultiReader(dec.Buffered(), body)
	buf := make([]byte, 32<<10)
	for {
		n, err := rest.Read(buf)
		switch {
		case len(bytes.TrimLeft(buf[:n], " \t\r\n")) > 0:
			return errTrailingData
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		}
	}
}

// writeDecodeError answers 413 for a body over the limit and 400 with the reason for any other decoding error.
func writeDecodeError(w http.ResponseWriter, err error) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
}

// decodeExpectation decodes one expectation strictly, rejecting null.
func decodeExpectation(w http.ResponseWriter, r *http.Request) (*models.Expectation, error) {
	var req *models.Expectation
	if err := decodeStrict(w, r, &req); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errNotObject
	}
	return req, nil
}

// storeErrorStatus picks the HTTP status for an error from adding or updating an expectation.
func storeErrorStatus(err error) int {
	if errors.Is(err, expectations.ErrInvalidExpectation) {
		return http.StatusBadRequest
	}
	if errors.Is(err, expectations.ErrExpectationNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// AddExpectationHandler handles the creation of a new expectation via API.
func (h *Server) AddExpectationHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req, err := decodeExpectation(w, r)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.HasPrefix(req.MockResponse, "@") {
		http.Error(w, errFileMock, http.StatusBadRequest)
		return
	}
	// An existing ID upserts (200), a fresh ID is created (201). The check and
	// the add do not share a lock: concurrent POSTs of one ID may swap the
	// statuses; the stored data is the same either way.
	// ponytail: pre-check only for the status; make AddExpectation report the
	// upsert if the status ever has to be exact.
	status := http.StatusCreated
	if req.ID != uuid.Nil {
		if _, err := h.store.GetExpectation(req.ID.String()); err == nil {
			status = http.StatusOK
		}
	}
	if err := h.store.AddExpectation(req); err != nil {
		log.Printf("Failed to add expectation: %v", err)
		http.Error(w, fmt.Sprintf("Failed to add expectation: %v", err), storeErrorStatus(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Return the ID of the created expectation
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id": req.ID,
	}); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// maxWait caps how long a single blocking expectation check may wait.
const maxWait = 60 * time.Second

// CheckExpectationHandler checks if an expectation was matched.
// With ?wait=<duration> (and optionally ?count=<n>, default 1) it blocks
// until the expectation matched count times in total. A wait that ends
// without reaching count (deadline, disconnect or shutdown) answers 200
// with "timed_out": true and the X-Mock-Server: timed-out header; a timeout
// is not an error. Removing, clearing or replacing the expectation ends the
// wait with 404.
func (h *Server) CheckExpectationHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "Missing id parameter", http.StatusBadRequest)
		return
	}

	waitStr := r.URL.Query().Get("wait")
	countStr := r.URL.Query().Get("count")

	count := 1
	if countStr != "" {
		n, err := strconv.Atoi(countStr)
		if err != nil || n < 1 {
			http.Error(w, fmt.Sprintf("invalid count %q: expected an integer of at least 1", countStr), http.StatusBadRequest)
			return
		}
		count = n
	}

	var wait time.Duration
	if waitStr != "" {
		d, err := time.ParseDuration(waitStr)
		switch {
		case err != nil:
			http.Error(w, fmt.Sprintf("invalid wait %q: expected a duration like \"10s\"; a unit is required", waitStr), http.StatusBadRequest)
			return
		case d < 0:
			http.Error(w, fmt.Sprintf("invalid wait %q: wait must not be negative", waitStr), http.StatusBadRequest)
			return
		case d > maxWait:
			http.Error(w, fmt.Sprintf("invalid wait %q: wait must be at most %s", waitStr, maxWait), http.StatusBadRequest)
			return
		}
		wait = d
	}

	if countStr != "" && wait == 0 {
		http.Error(w, "count requires wait longer than 0", http.StatusBadRequest)
		return
	}

	if wait == 0 {
		matched, err := h.store.MatchedCount(id)
		if err != nil {
			http.Error(w, "Expectation not found", http.StatusNotFound)
			return
		}
		writeMatchStatus(w, matched, false)
		return
	}

	e, err := h.store.GetExpectation(id)
	if err != nil {
		http.Error(w, "Expectation not found", http.StatusNotFound)
		return
	}
	if e.Times != nil && count > *e.Times {
		http.Error(w, fmt.Sprintf("count %d is above the expectation's times %d", count, *e.Times), http.StatusBadRequest)
		return
	}

	matchedCount, satisfied, err := h.store.Wait(r.Context(), id, count, wait, h.shutdownCh)
	switch {
	case errors.Is(err, expectations.ErrExpectationNotFound):
		http.Error(w, "Expectation not found", http.StatusNotFound)
	case errors.Is(err, expectations.ErrTooManyWaiters):
		http.Error(w, "too many waiters", http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, "Failed to wait for expectation", http.StatusInternalServerError)
	default:
		writeMatchStatus(w, matchedCount, !satisfied)
	}
}

// writeMatchStatus writes the match status of an expectation. timedOut marks
// a wait that ended without reaching the requested count; "timed_out" is
// only present then, and "matched" keeps meaning matched_count > 0.
func writeMatchStatus(w http.ResponseWriter, matchedCount int, timedOut bool) {
	w.Header().Set("Content-Type", "application/json")
	body := map[string]any{
		"matched":       matchedCount > 0,
		"matched_count": matchedCount,
	}
	if timedOut {
		w.Header().Set("X-Mock-Server", "timed-out")
		body["timed_out"] = true
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// RemoveExpectationHandler removes an expectation.
func (h *Server) RemoveExpectationHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "Missing id parameter", http.StatusBadRequest)
		return
	}

	if err := h.store.RemoveExpectation(id); err != nil {
		http.Error(w, "Expectation not found", http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// UpdateExpectationHandler updates an existing expectation.
func (h *Server) UpdateExpectationHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "Missing id parameter", http.StatusBadRequest)
		return
	}

	req, err := decodeExpectation(w, r)
	if err != nil {
		writeDecodeError(w, err)
		return
	}

	if err := h.store.UpdateExpectation(id, req); err != nil {
		log.Printf("Failed to update expectation: %v", err)
		http.Error(w, fmt.Sprintf("Failed to update expectation: %v", err), storeErrorStatus(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id": id,
	}); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// PatchExpectationHandler merges the fields supplied in the request body into
// an existing expectation; fields the body omits keep their stored values.
func (h *Server) PatchExpectationHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "Missing id parameter", http.StatusBadRequest)
		return
	}

	var patch models.ExpectationPatch
	if err := decodeStrict(w, r, &patch); err != nil {
		writeDecodeError(w, err)
		return
	}

	if err := h.store.PatchExpectation(id, &patch); err != nil {
		if errors.Is(err, expectations.ErrExpectationNotFound) {
			http.Error(w, "Expectation not found", http.StatusNotFound)
			return
		}
		log.Printf("Failed to patch expectation: %v", err)
		http.Error(w, fmt.Sprintf("Failed to patch expectation: %v", err), storeErrorStatus(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id": id,
	}); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// GetAllExpectationsHandler returns all available expectations.
func (h *Server) GetAllExpectationsHandler(w http.ResponseWriter, _ *http.Request) {
	exps := h.store.DumpAvailableExpectations()

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(exps); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// ReplaceExpectationsHandler replaces the whole expectation set with the array in the request body.
func (h *Server) ReplaceExpectationsHandler(w http.ResponseWriter, r *http.Request) {
	var decoded []*models.Expectation
	if err := decodeStrict(w, r, &decoded); err != nil {
		writeDecodeError(w, err)
		return
	}
	if decoded == nil {
		http.Error(w, "Invalid request body: expected a JSON array", http.StatusBadRequest)
		return
	}
	req, err := models.NonNull(decoded)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
		return
	}
	for i := range req {
		if strings.HasPrefix(req[i].MockResponse, "@") {
			http.Error(w, errFileMock, http.StatusBadRequest)
			return
		}
	}

	ids, err := h.store.ReplaceExpectations(req)
	if err != nil {
		log.Printf("Failed to replace expectations: %v", err)
		http.Error(w, fmt.Sprintf("Failed to replace expectations: %v", err), storeErrorStatus(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(ids); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}
