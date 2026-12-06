package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/andboson/mock-server/internal/models"
	"github.com/andboson/mock-server/internal/services/expectations"
)

const errFileMock = "file-based mock responses cannot be set via the API"

// decodeStrict decodes JSON from r into v, rejecting fields v does not have.
func decodeStrict(r io.Reader, v any) error {
	return newStrictDecoder(r).Decode(v)
}

func newStrictDecoder(r io.Reader) *json.Decoder {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	return dec
}

// storeErrorStatus picks the HTTP status for an error from adding or updating an expectation.
func storeErrorStatus(err error) int {
	if errors.Is(err, expectations.ErrInvalidExpectation) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// AddExpectationHandler handles the creation of a new expectation via API.
func (h *Server) AddExpectationHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req models.Expectation
	if err := decodeStrict(r.Body, &req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(req.MockResponse, "@") {
		http.Error(w, errFileMock, http.StatusBadRequest)
		return
	}
	if err := h.store.AddExpectation(&req); err != nil {
		log.Printf("Failed to add expectation: %v", err)
		http.Error(w, fmt.Sprintf("Failed to add expectation: %v", err), storeErrorStatus(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	// Return the ID of the created expectation
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id": req.ID,
	}); err != nil {
		log.Printf("Failed to write response: %v", err)
	}
}

// CheckExpectationHandler checks if an expectation was matched.
func (h *Server) CheckExpectationHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "Missing id parameter", http.StatusBadRequest)
		return
	}

	count, err := h.store.MatchedCount(id)
	if err != nil {
		http.Error(w, "Expectation not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"matched":       count > 0,
		"matched_count": count,
	}); err != nil {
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

	var req models.Expectation
	if err := decodeStrict(r.Body, &req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
		return
	}

	if strings.HasPrefix(req.MockResponse, "@") {
		existing, err := h.store.GetExpectation(id)
		if err != nil {
			http.Error(w, "Expectation not found", http.StatusNotFound)
			return
		}
		if existing.FileSourceOriginal != req.MockResponse {
			http.Error(w, errFileMock, http.StatusBadRequest)
			return
		}
	}

	if err := h.store.UpdateExpectation(id, &req); err != nil {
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
	var req []models.Expectation
	dec := newStrictDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
		return
	}
	if dec.More() {
		http.Error(w, "Invalid request body: unexpected data after the JSON array", http.StatusBadRequest)
		return
	}
	if req == nil {
		http.Error(w, "Invalid request body: expected a JSON array", http.StatusBadRequest)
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
