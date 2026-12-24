package models

import (
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func strPtr(s string) *string {
	return &s
}

func TestExpectation_Compile(t *testing.T) {
	tests := []struct {
		name        string
		expectation *Expectation
		wantErr     bool
	}{
		{
			name: "valid path regex",
			expectation: &Expectation{
				Path:    strPtr("^/api/v1/users/\\d+$"),
				Request: strPtr(""),
			},
			wantErr: false,
		},
		{
			name: "invalid path regex",
			expectation: &Expectation{
				Path:    strPtr("["),
				Request: strPtr(""),
			},
			wantErr: true,
		},
		{
			name: "valid request regex",
			expectation: &Expectation{
				Path:    strPtr("/test"),
				Request: strPtr(`{"id":\d+}`),
			},
			wantErr: false,
		},
		{
			name: "invalid request regex",
			expectation: &Expectation{
				Path:    strPtr("/test"),
				Request: strPtr(`{"id": [`),
			},
			wantErr: true,
		},
		{
			name: "wildcards",
			expectation: &Expectation{
				Path:    strPtr(""),
				Request: strPtr(""),
			},
			wantErr: false,
		},
		{
			name: "empty strings",
			expectation: &Expectation{
				Path:    strPtr(""),
				Request: strPtr(""),
			},
			wantErr: false,
		},
		{
			name: "nil fields",
			expectation: &Expectation{
				Path:    nil,
				Request: nil,
			},
			wantErr: false,
		},
		{
			name: "asterisk wildcards",
			expectation: &Expectation{
				Path:    strPtr("*"),
				Request: strPtr("*"),
			},
			wantErr: false,
		},
		{
			name: "valid request_json",
			expectation: &Expectation{
				Path:        strPtr("/test"),
				RequestJSON: JSONMessage(`{"a":1}`),
			},
			wantErr: false,
		},
		{
			name: "invalid request_json",
			expectation: &Expectation{
				Path:        strPtr("/test"),
				RequestJSON: JSONMessage(`{"a":`),
			},
			wantErr: true,
		},
		{
			name: "request_json with trailing data",
			expectation: &Expectation{
				Path:        strPtr("/test"),
				RequestJSON: JSONMessage(`{"a":1} extra`),
			},
			wantErr: true,
		},
		{
			name: "request and request_json both set",
			expectation: &Expectation{
				Path:        strPtr("/test"),
				Request:     strPtr("x"),
				RequestJSON: JSONMessage(`{"a":1}`),
			},
			wantErr: true,
		},
		{
			name: "empty request and request_json both set",
			expectation: &Expectation{
				Path:        strPtr("/test"),
				Request:     strPtr(""),
				RequestJSON: JSONMessage(`{"a":1}`),
			},
			wantErr: true,
		},
		{
			name: "valid request_headers",
			expectation: &Expectation{
				Path: strPtr("/test"),
				RequestHeaders: map[string]string{
					"X-Exact":    "value",
					"X-Present":  "*",
					"X-Regex":    `re:^v[0-9]+$`,
					"X-Optional": "",
				},
			},
			wantErr: false,
		},
		{
			name: "invalid request_headers regex",
			expectation: &Expectation{
				Path:           strPtr("/test"),
				RequestHeaders: map[string]string{"X-Bad": "re:["},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.expectation.Compile()
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestExpectation_Match(t *testing.T) {
	tests := []struct {
		name        string
		expectation Expectation
		method      string
		path        string
		body        string
		want        bool
	}{
		// Method matching
		{
			name: "exact method match",
			expectation: Expectation{
				Method: strPtr("POST"),
				Path:   strPtr("/test"),
			},
			method: "POST",
			path:   "/test",
			want:   true,
		},
		{
			name: "case insensitive method match",
			expectation: Expectation{
				Method: strPtr("post"),
				Path:   strPtr("/test"),
			},
			method: "POST",
			path:   "/test",
			want:   true,
		},
		{
			name: "wildcard method match",
			expectation: Expectation{
				Method: strPtr(""),
				Path:   strPtr("/test"),
			},
			method: "DELETE",
			path:   "/test",
			want:   true,
		},
		{
			name: "method mismatch",
			expectation: Expectation{
				Method: strPtr("POST"),
				Path:   strPtr("/test"),
			},
			method: "GET",
			path:   "/test",
			want:   false,
		},

		// Path matching
		{
			name: "exact path match",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("/users"),
			},
			method: "GET",
			path:   "/users",
			want:   true,
		},
		{
			name: "wildcard path match",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("*"),
			},
			method: "GET",
			path:   "/any/path",
			want:   true,
		},
		{
			name: "regex path match",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr(`^/users/\d+$`),
			},
			method: "GET",
			path:   "/users/123",
			want:   true,
		},
		{
			name: "regex path mismatch",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr(`^/users/\d+$`),
			},
			method: "GET",
			path:   "/users/abc",
			want:   false,
		},
		{
			name: "path mismatch",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("/users"),
			},
			method: "GET",
			path:   "/admin",
			want:   false,
		},
		{
			name: "empty path mismatch",
			expectation: Expectation{
				Method: strPtr("GET"),
				Path:   strPtr("/users"),
			},
			method: "GET",
			path:   "",
			want:   false,
		},

		// Body matching
		{
			name: "exact body match",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr(`{"foo":"bar"}`),
			},
			method: "POST",
			path:   "/data",
			body:   `{"foo":"bar"}`,
			want:   true,
		},
		{
			name: "wildcard body match",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr(""),
			},
			method: "POST",
			path:   "/data",
			body:   `{"random":"json"}`,
			want:   true,
		},
		{
			name: "regex body match",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr(`"id":\d+`),
			},
			method: "POST",
			path:   "/data",
			body:   `{"id":123}`,
			want:   true,
		},
		{
			name: "body mismatch",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr(`{"foo":"bar"}`),
			},
			method: "POST",
			path:   "/data",
			body:   `{"foo":"baz"}`,
			want:   false,
		},
		{
			name: "GET with query params match",
			expectation: Expectation{
				Method:  strPtr("GET"),
				Path:    strPtr("/data"),
				Request: strPtr(`foo=bar&baz=qux`),
			},
			method: "GET",
			path:   "/data",
			body:   `foo=bar&baz=qux`,
			want:   true,
		},
		{
			name: "GET with query params different order",
			expectation: Expectation{
				Method:  strPtr("GET"),
				Path:    strPtr("/data"),
				Request: strPtr(`foo=bar&baz=qux`),
			},
			method: "GET",
			path:   "/data",
			body:   `baz=qux&foo=bar`,
			want:   true,
		},
		{
			name: "GET with query params mismatch",
			expectation: Expectation{
				Method:  strPtr("GET"),
				Path:    strPtr("/data"),
				Request: strPtr(`foo=bar`),
			},
			method: "GET",
			path:   "/data",
			body:   `foo=baz`,
			want:   false,
		},
		{
			name: "empty body match expectation empty",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr(""),
			},
			method: "POST",
			path:   "/data",
			body:   "",
			want:   true,
		},
		{
			name: "empty body mismatch expectation not empty",
			expectation: Expectation{
				Method:  strPtr("POST"),
				Path:    strPtr("/data"),
				Request: strPtr("something"),
			},
			method: "POST",
			path:   "/data",
			body:   "",
			want:   false,
		},
		{
			name: "DELETE ignores body",
			expectation: Expectation{
				Method:  strPtr("DELETE"),
				Path:    strPtr("/resource"),
				Request: strPtr(`some body`),
			},
			method: "DELETE",
			path:   "/resource",
			body:   `any body`,
			want:   false,
		},
		{
			name: "PUT matches body",
			expectation: Expectation{
				Method:  strPtr("PUT"),
				Path:    strPtr("/resource"),
				Request: strPtr(`{"updated":true}`),
			},
			method: "PUT",
			path:   "/resource",
			body:   `{"updated":true}`,
			want:   true,
		},
		{
			name: "PUT body mismatch",
			expectation: Expectation{
				Method:  strPtr("PUT"),
				Path:    strPtr("/resource"),
				Request: strPtr(`{"updated":true}`),
			},
			method: "PUT",
			path:   "/resource",
			body:   `{"updated":false}`,
			want:   false,
		},
		{
			name: "PATCH matches body",
			expectation: Expectation{
				Method:  strPtr("PATCH"),
				Path:    strPtr("/resource"),
				Request: strPtr(`{"patch":true}`),
			},
			method: "PATCH",
			path:   "/resource",
			body:   `{"patch":true}`,
			want:   true,
		},
		{
			name: "PATCH body mismatch",
			expectation: Expectation{
				Method:  strPtr("PATCH"),
				Path:    strPtr("/resource"),
				Request: strPtr(`{"patch":true}`),
			},
			method: "PATCH",
			path:   "/resource",
			body:   `{"patch":false}`,
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Compile regex if needed for the test case
			err := tt.expectation.Compile()
			require.NoError(t, err)

			got := tt.expectation.Match(tt.method, tt.path, tt.body, nil)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestExpectation_Match_RequestJSON(t *testing.T) {
	tests := []struct {
		name        string
		requestJSON string
		body        string
		want        bool
	}{
		// Subset semantics: extra keys in the body are ignored
		{name: "subset with extra keys", requestJSON: `{"a":1}`, body: `{"a":1,"b":2}`, want: true},
		{name: "key order and whitespace irrelevant", requestJSON: `{"a":1,"b":2}`, body: "{\n  \"b\": 2,\n  \"a\": 1\n}", want: true},
		{name: "nested object subset", requestJSON: `{"user":{"id":7}}`, body: `{"user":{"id":7,"name":"x"},"ts":1}`, want: true},
		{name: "nested key missing", requestJSON: `{"user":{"id":7}}`, body: `{"user":{}}`, want: false},
		{name: "nested value differs", requestJSON: `{"user":{"id":7}}`, body: `{"user":{"id":8}}`, want: false},
		{name: "key missing", requestJSON: `{"a":1}`, body: `{"b":1}`, want: false},
		{name: "value differs", requestJSON: `{"a":1}`, body: `{"a":2}`, want: false},

		// Shape mismatches never match
		{name: "body is array", requestJSON: `{"a":1}`, body: `[1]`, want: false},
		{name: "body is string", requestJSON: `{"a":1}`, body: `"a"`, want: false},
		{name: "body is number", requestJSON: `{"a":1}`, body: `1`, want: false},
		{name: "body is null", requestJSON: `{"a":1}`, body: `null`, want: false},
		{name: "body not JSON", requestJSON: `{"a":1}`, body: `not json`, want: false},
		{name: "body empty", requestJSON: `{"a":1}`, body: ``, want: false},
		{name: "body with trailing data", requestJSON: `{"a":1}`, body: `{"a":1} trailing`, want: false},

		// Arrays: same length, same order, elements matched recursively
		{name: "array equal", requestJSON: `{"tags":["a","b"]}`, body: `{"tags":["a","b"],"x":1}`, want: true},
		{name: "array order differs", requestJSON: `{"tags":["a","b"]}`, body: `{"tags":["b","a"]}`, want: false},
		{name: "array length differs", requestJSON: `{"tags":["a","b"]}`, body: `{"tags":["a","b","c"]}`, want: false},
		{name: "array of objects subset per element", requestJSON: `{"items":[{"id":1}]}`, body: `{"items":[{"id":1,"sku":"x"}]}`, want: true},
		{name: "array element differs", requestJSON: `{"items":[{"id":1}]}`, body: `{"items":[{"id":2}]}`, want: false},
		{name: "top-level array equal", requestJSON: `[1,2]`, body: `[1,2]`, want: true},
		{name: "top-level array order differs", requestJSON: `[1,2]`, body: `[2,1]`, want: false},

		// Numbers compare by value
		{name: "int equals float", requestJSON: `{"n":1}`, body: `{"n":1.0}`, want: true},
		{name: "float equals int", requestJSON: `{"n":1.0}`, body: `{"n":1}`, want: true},
		{name: "exponent form", requestJSON: `{"n":1e2}`, body: `{"n":100}`, want: true},
		{name: "number differs", requestJSON: `{"n":1}`, body: `{"n":2}`, want: false},
		{name: "number vs string", requestJSON: `{"n":1}`, body: `{"n":"1"}`, want: false},
		{name: "large int exact", requestJSON: `{"id":9007199254740993}`, body: `{"id":9007199254740993}`, want: true},
		{name: "large int differs", requestJSON: `{"id":9007199254740993}`, body: `{"id":9007199254740994}`, want: false},

		// null matches only null; booleans and strings by value
		{name: "null matches null", requestJSON: `{"a":null}`, body: `{"a":null}`, want: true},
		{name: "null vs missing key", requestJSON: `{"a":null}`, body: `{}`, want: false},
		{name: "null vs value", requestJSON: `{"a":null}`, body: `{"a":false}`, want: false},
		{name: "bool matches", requestJSON: `{"ok":true}`, body: `{"ok":true}`, want: true},
		{name: "bool differs", requestJSON: `{"ok":true}`, body: `{"ok":false}`, want: false},
		{name: "string matches", requestJSON: `{"s":"x"}`, body: `{"s":"x"}`, want: true},
		{name: "string differs", requestJSON: `{"s":"x"}`, body: `{"s":"y"}`, want: false},

		// Non-object expectations compare the whole body
		{name: "string expectation", requestJSON: `"ping"`, body: `"ping"`, want: true},
		{name: "number expectation", requestJSON: `42`, body: `42`, want: true},
		{name: "null expectation matches null body", requestJSON: `null`, body: `null`, want: true},
		{name: "null expectation vs object body", requestJSON: `null`, body: `{}`, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Expectation{
				Method:      strPtr("POST"),
				Path:        strPtr("/test"),
				RequestJSON: JSONMessage(tt.requestJSON),
			}
			require.NoError(t, e.Compile())
			require.Equal(t, tt.want, e.Match("POST", "/test", tt.body, nil))
		})
	}
}

func TestExpectation_Match_RequestHeaders(t *testing.T) {
	tests := []struct {
		name        string
		expectation Expectation
		headers     http.Header
		want        bool
	}{
		{
			name:        "absent request_headers never constrains",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x")},
			headers:     http.Header{"X-Tenant": {"acme"}},
			want:        true,
		},
		{
			name:        "empty request_headers never constrains",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{}},
			want:        true,
		},
		{
			name:        "exact match",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tenant": "acme"}},
			headers:     http.Header{"X-Tenant": {"acme"}},
			want:        true,
		},
		{
			name:        "exact match on value is case sensitive",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tenant": "acme"}},
			headers:     http.Header{"X-Tenant": {"ACME"}},
			want:        false,
		},
		{
			name:        "header name match is case insensitive",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"x-tenant": "acme"}},
			headers:     http.Header{"X-Tenant": {"acme"}},
			want:        true,
		},
		{
			name:        "star requires presence",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"Authorization": "*"}},
			headers:     http.Header{"Authorization": {"Bearer anything"}},
			want:        true,
		},
		{
			name:        "star fails when header missing",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"Authorization": "*"}},
			headers:     http.Header{},
			want:        false,
		},
		{
			name:        "re prefix matches the value against the regex",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Version": `re:^v[0-9]+$`}},
			headers:     http.Header{"X-Version": {"v2"}},
			want:        true,
		},
		{
			name:        "re prefix fails when no value matches",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Version": `re:^v[0-9]+$`}},
			headers:     http.Header{"X-Version": {"beta"}},
			want:        false,
		},
		{
			name:        "empty rule is not required and a missing header passes",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Optional": ""}},
			headers:     http.Header{},
			want:        true,
		},
		{
			name:        "empty rule imposes no constraint when present",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Optional": ""}},
			headers:     http.Header{"X-Optional": {"anything"}},
			want:        true,
		},
		{
			name:        "missing header fails the match",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tenant": "acme"}},
			headers:     http.Header{},
			want:        false,
		},
		{
			name:        "repeated header: any value matching satisfies the rule",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tag": "b"}},
			headers:     http.Header{"X-Tag": {"a", "b", "c"}},
			want:        true,
		},
		{
			name:        "repeated header: none matching fails",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tag": "d"}},
			headers:     http.Header{"X-Tag": {"a", "b"}},
			want:        false,
		},
		{
			name:        "every rule must match",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tenant": "acme", "Authorization": "*"}},
			headers:     http.Header{"X-Tenant": {"acme"}},
			want:        false,
		},
		{
			name:        "all rules match",
			expectation: Expectation{Method: strPtr("POST"), Path: strPtr("/x"), RequestHeaders: map[string]string{"X-Tenant": "acme", "Authorization": "*"}},
			headers:     http.Header{"X-Tenant": {"acme"}, "Authorization": {"Bearer x"}},
			want:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, tt.expectation.Compile())
			require.Equal(t, tt.want, tt.expectation.Match("POST", "/x", "", tt.headers))
		})
	}
}

func TestExpectation_String(t *testing.T) {
	tests := []struct {
		name        string
		expectation Expectation
		expected    string
	}{
		{
			name: "all fields set",
			expectation: Expectation{
				Method:     strPtr("GET"),
				Path:       strPtr("/api/test"),
				Request:    strPtr(`{"id":1}`),
				StatusCode: 200,
			},
			expected: `Expectation(Method=GET, Path=/api/test, Request={"id":1}, StatusCode=200)`,
		},
		{
			name: "nil Request field",
			expectation: Expectation{
				Method:     strPtr("GET"),
				Path:       strPtr("/api/test"),
				Request:    nil,
				StatusCode: 200,
			},
			expected: "Expectation(Method=GET, Path=/api/test, Request=*, StatusCode=200)",
		},
		{
			name: "all nil fields",
			expectation: Expectation{
				Method:     nil,
				Path:       nil,
				Request:    nil,
				StatusCode: 404,
			},
			expected: "Expectation(Method=*, Path=*, Request=*, StatusCode=404)",
		},
		{
			name: "empty string fields",
			expectation: Expectation{
				Method:     strPtr(""),
				Path:       strPtr(""),
				Request:    strPtr(""),
				StatusCode: 201,
			},
			expected: "Expectation(Method=, Path=, Request=, StatusCode=201)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.expectation.String()
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestExpectation_CheckMockResponse(t *testing.T) {
	t.Run("no @ prefix", func(t *testing.T) {
		e := &Expectation{
			MockResponse: "simple response",
		}
		err := e.CheckMockResponse()
		require.NoError(t, err)
		require.Equal(t, "simple response", e.MockResponse)
	})

	t.Run("valid file", func(t *testing.T) {
		content := "file content"
		tmpfile, err := os.CreateTemp("", "mock_response_*.txt")
		require.NoError(t, err)
		defer os.Remove(tmpfile.Name()) //nolint:errcheck

		_, err = tmpfile.WriteString(content)
		require.NoError(t, err)
		err = tmpfile.Close()
		require.NoError(t, err)

		originalPath := "@" + tmpfile.Name()
		e := &Expectation{
			MockResponse: originalPath,
		}
		err = e.CheckMockResponse()
		require.NoError(t, err)
		require.Equal(t, content, e.MockResponse)
		require.Equal(t, originalPath, e.FileSourceOriginal)
	})

	t.Run("non-existent file", func(t *testing.T) {
		e := &Expectation{
			MockResponse: "@non_existent_file.txt",
		}
		err := e.CheckMockResponse()
		require.Error(t, err)
		require.Contains(t, err.Error(), "reading mock response file")
	})
}

func TestExpectation_CreateID(t *testing.T) {
	e := &Expectation{}
	require.Equal(t, uuid.Nil, e.ID)

	e.CreateID()
	require.NotEqual(t, uuid.Nil, e.ID)

	// Create another ID and verify it's different
	firstID := e.ID
	e.CreateID()
	require.NotEqual(t, firstID, e.ID)
}

func TestExpectation_InjectedError_SeededComparisonIsStrict(t *testing.T) {
	seed := 1
	e := &Expectation{StatusCode: 503, ErrorRate: 1, Seed: &seed}
	e.RefreshFault()

	// The PCG stream for seed 1 draws exactly one value below the rate
	// (index 14) and exactly one value equal to it (index 66). The
	// comparison must be strict <: under <= the draw at index 66 would
	// inject too, shifting the sequence by +1pp for every seeded rate.
	want := make([]bool, 100)
	want[14] = true
	for i := range want {
		require.Equal(t, want[i], e.InjectedError(), "injected error at draw %d", i)
	}
}

func TestExpectation_IncrementMatchedCount(t *testing.T) {
	e := &Expectation{}
	require.Equal(t, 0, e.MatchedCount)

	e.IncrementMatchedCount()
	require.Equal(t, 1, e.MatchedCount)

	e.IncrementMatchedCount()
	require.Equal(t, 2, e.MatchedCount)

	// Verify it works with initial count
	e2 := &Expectation{MatchedCount: 10}
	e2.IncrementMatchedCount()
	require.Equal(t, 11, e2.MatchedCount)
}

func TestExpectation_NearMiss(t *testing.T) {
	sp := func(s string) *string { return &s }
	tests := []struct {
		name    string
		e       Expectation
		body    string
		headers http.Header
		want    bool
	}{
		{"body differs", Expectation{Method: sp("POST"), Path: sp("/a"), Request: sp("x")}, "b", nil, true},
		{"body matches", Expectation{Method: sp("POST"), Path: sp("/a"), Request: sp("b")}, "b", nil, false},
		{"method differs", Expectation{Method: sp("GET"), Path: sp("/a"), Request: sp("x")}, "b", nil, false},
		{"path differs", Expectation{Method: sp("POST"), Path: sp("/z"), Request: sp("x")}, "b", nil, false},
		{"no request", Expectation{Method: sp("POST"), Path: sp("/a")}, "b", nil, false},
		{"wildcard request", Expectation{Method: sp("POST"), Path: sp("/a"), Request: sp("*")}, "b", nil, false},
		{"request_json body not JSON", Expectation{Method: sp("POST"), Path: sp("/a"), RequestJSON: JSONMessage(`{"a":1}`)}, "b", nil, true},
		{"request_json body differs", Expectation{Method: sp("POST"), Path: sp("/a"), RequestJSON: JSONMessage(`{"a":1}`)}, `{"a":2}`, nil, true},
		{"request_json body matches", Expectation{Method: sp("POST"), Path: sp("/a"), RequestJSON: JSONMessage(`{"a":1}`)}, `{"a":1,"x":2}`, nil, false},
		{"header missing", Expectation{Method: sp("POST"), Path: sp("/a"), RequestHeaders: map[string]string{"X-Tenant": "acme"}}, "b", nil, true},
		{"header differs", Expectation{Method: sp("POST"), Path: sp("/a"), RequestHeaders: map[string]string{"X-Tenant": "acme"}}, "b", http.Header{"X-Tenant": {"globex"}}, true},
		{"header matches", Expectation{Method: sp("POST"), Path: sp("/a"), RequestHeaders: map[string]string{"X-Tenant": "acme"}}, "b", http.Header{"X-Tenant": {"acme"}}, false},
		{"header not required and missing", Expectation{Method: sp("POST"), Path: sp("/a"), RequestHeaders: map[string]string{"X-Optional": ""}}, "b", nil, false},
		{"body and headers differ", Expectation{Method: sp("POST"), Path: sp("/a"), Request: sp("x"), RequestHeaders: map[string]string{"X-Tenant": "acme"}}, "b", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, tt.e.Compile())
			require.Equal(t, tt.want, tt.e.NearMiss("POST", "/a", tt.body, tt.headers))
		})
	}
}

func Test_Match_requestPatternEdges(t *testing.T) {
	tests := []struct {
		name, pattern, method, body string
		want                        bool
	}{
		{"^$ matches an empty body", "^$", "POST", "", true},
		{"^$ matches an empty GET query", "^$", "GET", "", true},
		{"^$ rejects a body", "^$", "POST", "x", false},
		{"^$ rejects its own text", "^$", "POST", "^$", false},
		{"^$ rejects a query", "^$", "GET", "a=1", false},
		{".* still rejects an empty body", ".*", "POST", "", false},
		{"a malformed query pattern is not compared by its valid part", "a=1&b=%zz", "GET", "a=1", false},
		{"a malformed query is not compared by its valid part", "b=2&a=1", "GET", "a=1&b=2&c=%zz", false},
		{"a malformed query pattern is a regex", "^a=[0-9]+;?$", "GET", "a=12", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Expectation{Request: new(tt.pattern)}
			require.NoError(t, e.Compile())
			require.Equal(t, tt.want, e.Match(tt.method, "/x", tt.body, nil))
		})
	}
}
