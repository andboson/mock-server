package models

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/http/httputil"
	"time"

	"moul.io/http2curl"
)

type HistoryItem struct {
	http.Request
	Seq             int64 // monotonic sequence assigned when recorded; survives ClearHistory
	BodyOriginal    string
	BodyMock        string
	Dump            string
	CurlCommand     string
	MockMatched     bool
	ExpectationID   string
	ExpectationName string // name of the matched Expectation, display only
	Date            time.Time
}

func (hi *HistoryItem) String() string {
	return fmt.Sprintf("HistoryItem(Date=%s, MockMatched=%t, CurlCommand=%s)", hi.Date.Format(time.RFC3339), hi.MockMatched, hi.CurlCommand)
}

// PrintString returns html with request and mock data escaped
func (hi *HistoryItem) PrintString() template.HTML {
	buff := bytes.NewBuffer(nil)
	fmt.Fprintf(
		buff,
		"<pre >request:<code class=\"language-json\">%s</code></pre>",
		html.EscapeString(hi.Dump),
	)

	if hi.BodyMock != "" {
		fmt.Fprintf(
			buff,
			"<pre>mock response:<code class=\"language-json\">%s</code></pre>",
			html.EscapeString(hi.BodyMock),
		)
	} else if !hi.MockMatched {
		fmt.Fprintf(
			buff,
			"<pre >mock response:<code class=\"language-json\">%s</code></pre>",
			"request wasn't matched",
		)
	} else {
		fmt.Fprintf(
			buff,
			"<pre >mock response:<code class=\"language-json\">%s</code></pre>",
			"request was matched but mock response is empty",
		)
	}

	return template.HTML(buff.String())
}

func HistoryItemFromHTTPRequest(req http.Request) (*HistoryItem, error) {
	if req.Body == nil {
		req.Body = http.NoBody
	}
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read body: %w", err)
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(data))

	curlCommand, err := http2curl.GetCurlCommand(&req)
	if err != nil {
		return nil, fmt.Errorf("failed to generate curl command: %w", err)
	}

	dump, err := httputil.DumpRequest(&req, true)
	if err != nil {
		return nil, fmt.Errorf("failed to dump request: %w", err)
	}

	return &HistoryItem{
		Request:      req,
		BodyOriginal: string(data),
		Dump:         string(dump),
		Date:         time.Now(),
		CurlCommand:  curlCommand.String(),
	}, nil
}

type History struct {
	Values []HistoryItem
}

func (h *History) AddItem(item HistoryItem) {
	h.Values = append(h.Values, item)
}

// HistoryEntry is the JSON view of a HistoryItem.
type HistoryEntry struct {
	Seq             int64               `json:"seq"`
	Date            time.Time           `json:"date"`
	Method          string              `json:"method"`
	Path            string              `json:"path"`
	Query           string              `json:"query,omitempty"`
	Headers         map[string][]string `json:"headers"`
	Body            string              `json:"body"`
	Matched         bool                `json:"matched"`
	ExpectationID   string              `json:"expectation_id,omitempty"`
	ExpectationName string              `json:"expectation_name,omitempty"`
	Response        string              `json:"response,omitempty"`
	Curl            string              `json:"curl"`
}

// Entry converts the item to its JSON view.
func (hi *HistoryItem) Entry() HistoryEntry {
	e := HistoryEntry{
		Seq:             hi.Seq,
		Date:            hi.Date,
		Method:          hi.Method,
		Headers:         map[string][]string{},
		Body:            hi.BodyOriginal,
		Matched:         hi.MockMatched,
		ExpectationID:   hi.ExpectationID,
		ExpectationName: hi.ExpectationName,
		Response:        hi.BodyMock,
		Curl:            hi.CurlCommand,
	}
	if hi.URL != nil {
		e.Path = hi.URL.Path
		e.Query = hi.URL.RawQuery
	}
	if hi.Header != nil {
		e.Headers = hi.Header
	}

	return e
}
