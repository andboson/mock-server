// Package client provides a Go client for interacting with the Mock Server API.
// It allows users to programmatically create expectations, check for matches,
// and manage mock rules within the Mock Server.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is a client for the Mock Server API.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// New creates a new Client.
// baseURL should include the scheme and host, e.g., "http://localhost:8081".
// If httpClient is nil, http.DefaultClient is used.
func New(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
	}
}

// CreateExpectation adds a new expectation to the server.
func (c *Client) CreateExpectation(ctx context.Context, exp ExpectationCreate) (*ExpectationID, error) {
	var resp ExpectationID
	err := c.do(ctx, http.MethodPost, "/api/expectation", exp, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to create expectation: %w", err)
	}
	return &resp, nil
}

// UpdateExpectation updates an existing expectation.
func (c *Client) UpdateExpectation(ctx context.Context, id string, exp ExpectationCreate) (*ExpectationID, error) {
	var resp ExpectationID
	err := c.do(ctx, http.MethodPut, fmt.Sprintf("/api/expectation/%s", id), exp, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to update expectation: %w", err)
	}
	return &resp, nil
}

// PatchExpectation merges the fields of patch into an existing expectation;
// fields left out of the patch keep their stored values.
func (c *Client) PatchExpectation(ctx context.Context, id string, patch ExpectationPatch) (*ExpectationID, error) {
	var resp ExpectationID
	err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/api/expectation/%s", id), patch, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to patch expectation: %w", err)
	}
	return &resp, nil
}

// CheckExpectation checks if an expectation was matched.
func (c *Client) CheckExpectation(ctx context.Context, id string) (*MatchStatus, error) {
	var resp MatchStatus
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/expectation/%s", id), nil, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to check expectation: %w", err)
	}
	return &resp, nil
}

// WaitForExpectation blocks until the expectation with the given ID has
// matched count times in total, or timeout elapses. A timeout is not an
// error: check the returned status's TimedOut, not Matched. A shorter
// http.Client.Timeout cuts the wait off earlier.
func (c *Client) WaitForExpectation(ctx context.Context, id string, timeout time.Duration, count int) (*MatchStatus, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("timeout must be positive")
	}
	if count < 1 {
		return nil, fmt.Errorf("count must be positive")
	}
	q := url.Values{}
	q.Set("wait", timeout.String())
	q.Set("count", strconv.Itoa(count))
	var resp MatchStatus
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/expectation/%s?%s", id, q.Encode()), nil, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to wait for expectation: %w", err)
	}
	return &resp, nil
}

// RemoveExpectation removes an expectation.
func (c *Client) RemoveExpectation(ctx context.Context, id string) error {
	if err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/api/expectation/%s", id), nil, nil); err != nil {
		return fmt.Errorf("failed to remove expectation: %w", err)
	}
	return nil
}

// GetExpectations gets all expectations.
func (c *Client) GetExpectations(ctx context.Context) ([]Expectation, error) {
	var resp []Expectation
	err := c.do(ctx, http.MethodGet, "/api/expectations", nil, &resp)
	if err != nil {
		return nil, fmt.Errorf("failed to get expectation list: %w", err)
	}
	return resp, nil
}

// GetHistory returns received requests, oldest first.
func (c *Client) GetHistory(ctx context.Context) ([]HistoryEntry, error) {
	var resp []HistoryEntry
	if err := c.do(ctx, http.MethodGet, "/api/history", nil, &resp); err != nil {
		return nil, fmt.Errorf("failed to get history: %w", err)
	}
	return resp, nil
}

// GetHistoryFiltered returns received requests, oldest first in the order recorded, narrowed by f.
func (c *Client) GetHistoryFiltered(ctx context.Context, f HistoryFilter) ([]HistoryEntry, error) {
	q := url.Values{}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if !f.Since.IsZero() {
		q.Set("since", f.Since.Format(time.RFC3339Nano))
	}
	var resp []HistoryEntry
	if err := c.do(ctx, http.MethodGet, "/api/history?"+q.Encode(), nil, &resp); err != nil {
		return nil, fmt.Errorf("failed to get history: %w", err)
	}
	return resp, nil
}

// WaitForHistory blocks until the history holds a request that arrived strictly
// after f.Since (zero Since: after the server received the wait), or timeout
// elapses. A timeout is not an error: check the returned TimedOut, which
// means the history holds no request that arrived in the window. A shorter
// http.Client.Timeout cuts the wait off earlier.
func (c *Client) WaitForHistory(ctx context.Context, f HistoryFilter, timeout time.Duration) (*HistoryWait, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("timeout must be positive")
	}
	q := url.Values{}
	q.Set("wait", timeout.String())
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if !f.Since.IsZero() {
		q.Set("since", f.Since.Format(time.RFC3339Nano))
	}
	req, err := c.newRequest(ctx, http.MethodGet, "/api/history?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to wait for history: %w", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to perform request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("server returned error status: %d", resp.StatusCode)
	}
	var entries []HistoryEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	return &HistoryWait{Entries: entries, TimedOut: resp.Header.Get("X-Mock-Server") == "timed-out"}, nil
}

// ClearHistory removes all recorded requests.
func (c *Client) ClearHistory(ctx context.Context) error {
	if err := c.do(ctx, http.MethodDelete, "/api/history", nil, nil); err != nil {
		return fmt.Errorf("failed to clear history: %w", err)
	}
	return nil
}

// ClearExpectations removes all expectations.
func (c *Client) ClearExpectations(ctx context.Context) error {
	if err := c.do(ctx, http.MethodDelete, "/api/expectations", nil, nil); err != nil {
		return fmt.Errorf("failed to clear expectations: %w", err)
	}
	return nil
}

// ReplaceExpectations replaces all expectations on the server with the given ones.
// It returns the new IDs, in the order of the input.
func (c *Client) ReplaceExpectations(ctx context.Context, exps []ExpectationCreate) ([]string, error) {
	if exps == nil {
		exps = []ExpectationCreate{} // a nil slice would marshal to null, which the server rejects
	}

	var ids []string
	if err := c.do(ctx, http.MethodPut, "/api/expectations", exps, &ids); err != nil {
		return nil, fmt.Errorf("failed to replace expectations: %w", err)
	}
	return ids, nil
}

// do simplifies making HTTP requests and decoding responses.
func (c *Client) do(ctx context.Context, method, path string, body interface{}, result interface{}) error {
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to perform request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	return c.handleResponse(resp, result)
}

func (c *Client) newRequest(ctx context.Context, method, path string, body interface{}) (*http.Request, error) {
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewReader(data)
	}

	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, url, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	return req, nil
}

func (c *Client) handleResponse(resp *http.Response, result interface{}) error {
	if resp.StatusCode >= 400 {
		return fmt.Errorf("server returned error status: %d", resp.StatusCode)
	}

	if result != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}
	}

	return nil
}
