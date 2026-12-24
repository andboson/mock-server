package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andboson/mock-server/v2/internal/models"
	"github.com/andboson/mock-server/v2/internal/services/expectations"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func writeConfig(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func Test_LoadExpectationsFromFile_rejectsMistakes(t *testing.T) {
	tests := []struct{ name, file, content, want string }{
		{"unknown JSON field", "e.json", `[{"path":"/x","body":"oops"}]`, "body"},
		{"unknown YAML field", "e.yaml", "- path: /x\n  status_code: 500\n", "status_code"},
		{"repeated YAML key", "e.yaml", "- path: /x\n  path: /y\n", "path"},
		{"data after the JSON array", "e.json", `[{"path":"/x"}] [{"path":"/y"}]`, "after the JSON array"},
		{"empty JSON file", "e.json", "", "empty JSON:"},
		{"YAML id that is not a UUID", "e.yaml", "- id: charge-1\n", "UUID"},
		{"null JSON config", "e.json", " null\n", "config is null"},
		{"null YAML config", "e.yaml", "null\n", "config is null"},
		{"NULL YAML config", "e.yaml", "NULL\n", "config is null"},
		{"tilde YAML config", "e.yaml", "---\n~\n", "config is null"},
		{"null JSON entry", "e.json", `[{"path":"/x"}, null]`, "expectation at index 1 is null"},
		{"bare YAML entry", "e.yaml", "- path: /x\n-\n", "expectation at index 1 is null"},
		{"null YAML entry", "e.yaml", "- path: /x\n- null\n", "expectation at index 1 is null"},
		{"NULL YAML entry", "e.yaml", "- path: /x\n- NULL\n", "expectation at index 1 is null"},
		{"tilde YAML entry", "e.yaml", "- path: /x\n- ~\n", "expectation at index 1 is null"},
		{"YAML alias to a null entry", "e.yaml", "- &a {path: /x}\n- *a\n- &n null\n- *n\n", "expectation at index 2 is null"},
		{"two YAML documents", "e.yaml", "- path: /x\n---\n- path: /y\n", "after the first YAML document"},
		{"null second YAML document", "e.yaml", "- path: /x\n---\nnull\n", "after the first YAML document"},
		{"content after an empty YAML document", "e.yaml", "---\n---\n- path: /x\n", "after the first YAML document"},
		{"content after two empty YAML documents", "e.yaml", "- path: /x\n---\n---\n- path: /y\n", "after the first YAML document"},
		{"unsupported extension", "e.txt", `[]`, ".json, .yaml or .yml"},
		{"missing extension", "expectations", `[]`, ".json, .yaml or .yml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.file, tt.content)
			err := (&Config{}).LoadExpectationsFromFile(path)

			require.ErrorContains(t, err, tt.want)
			require.ErrorContains(t, err, path)
		})
	}
}

func Test_LoadExpectationsFromFile_yamlAnchors(t *testing.T) {
	path := writeConfig(t, "e.yaml", `
- &base
  path: /a
  headers: &h {A: '1', B: '1'}
  request_headers: &rh {X: '1'}
  request_json: &j {a: 1, b: {c: true}}
- <<: *base
  path: /b
  headers: {<<: *h, B: '2'}
  request_headers: {<<: *rh, X: '2'}
  request_json: {<<: *j, a: 2}
`)
	c := &Config{}
	require.NoError(t, c.LoadExpectationsFromFile(path))

	got := c.Expectations()
	require.Len(t, got, 2)
	require.Equal(t, "/b", *got[1].Path)
	require.Equal(t, map[string]string{"A": "1", "B": "2"}, got[1].ResponseHeaders)
	require.Equal(t, map[string]string{"X": "2"}, got[1].RequestHeaders)
	require.JSONEq(t, `{"a":2,"b":{"c":true}}`, string(got[1].RequestJSON))
}

func Test_LoadExpectationsFromFile_yamlValuesKeepTheirMeaning(t *testing.T) {
	path := writeConfig(t, "e.yaml", "- request_json: {day: 2026-01-01, on_sale: yes, sizes: {1: s, true: t}}\n")
	c := &Config{}
	require.NoError(t, c.LoadExpectationsFromFile(path))
	require.JSONEq(t, `{"day":"2026-01-01","on_sale":true,"sizes":{"1":"s","true":"t"}}`, string(c.Expectations()[0].RequestJSON))
}

func Test_LoadExpectationsFromFile_accepted(t *testing.T) {
	tests := []struct {
		name, file, content string
		want                int
	}{
		{"empty YAML file", "e.yaml", "", 0},
		{"comment-only YAML file", "e.yaml", "# nothing yet\n", 0},
		{"lone YAML document marker", "e.yaml", "---\n", 0},
		{"YAML marker and comment", "e.yaml", "---\n# nothing yet\n", 0},
		{"empty YAML array", "e.yaml", "[]\n", 0},
		{"empty JSON array", "e.json", "[]", 0},
		{"leading YAML document marker", "e.yaml", "# mocks\n---\n- path: /x\n", 1},
		{"trailing YAML document marker", "e.yaml", "- path: /x\n---\n", 1},
		{"trailing YAML marker and comment", "e.yaml", "- path: /x\n---\n# end\n", 1},
		{"YAML document end marker", "e.yaml", "- path: /x\n...\n", 1},
		{"empty object in YAML", "e.yaml", "- {}\n", 1},
		{"empty object in JSON", "e.json", "[{}]", 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Config{}
			require.NoError(t, c.LoadExpectationsFromFile(writeConfig(t, tt.file, tt.content)))
			require.Len(t, c.Expectations(), tt.want)
		})
	}
}

func Test_LoadExpectationsFromFile_extensionCase(t *testing.T) {
	for name, content := range map[string]string{
		"e.JSON": `[{"path":"/x"}]`,
		"e.YML":  "- path: /x\n",
	} {
		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(writeConfig(t, name, content)))
		require.Len(t, c.Expectations(), 1, name)
	}
}

func Test_NewConfig_rejectsMistakesInEnv(t *testing.T) {
	for want, content := range map[string]string{
		"body":                           `[{"path":"/x","body":"oops"}]`,
		"after the JSON array":           `[{"path":"/x"}] trailing`,
		"config is null":                 `null`,
		"expectation at index 0 is null": `[null]`,
	} {
		t.Setenv(expectationsConfig, content)
		_, err := NewConfig()

		require.ErrorContains(t, err, want)
		require.ErrorContains(t, err, expectationsConfig)
	}
}

func Test_LoadExpectationsFromFile_exportedExpectations(t *testing.T) {
	source := expectations.NewStore()
	require.NoError(t, source.AddExpectation(&models.Expectation{
		Name: "charge", Times: new(2), Method: new("POST"), Path: new("^/x$"),
		RequestJSON: models.JSONMessage(`{"a":1}`), RequestHeaders: map[string]string{"X-A": "*"},
		StatusCode: 503, ResponseHeaders: map[string]string{"X-B": "b"}, MockResponse: "m",
		DelayMS: 5, ErrorRate: 50, Seed: new(7), RetryAfter: 3, StreamChunks: 2,
	}))
	_, ok := source.Match("POST", "/x", `{"a":1}`, map[string][]string{"X-A": {"1"}}, nil)
	require.True(t, ok)

	exported, err := json.Marshal(source.DumpAvailableExpectations())
	require.NoError(t, err)

	var generic any
	require.NoError(t, json.Unmarshal(exported, &generic))
	asYAML, err := yaml.Marshal(generic)
	require.NoError(t, err)

	var want []map[string]any
	require.NoError(t, json.Unmarshal(exported, &want))
	require.Equal(t, float64(1), want[0]["matched_count"])
	want[0]["matched_count"] = float64(0) // a restart counts from zero

	for name, content := range map[string]string{"e.json": string(exported), "e.yaml": string(asYAML)} {
		t.Run(name, func(t *testing.T) {
			c := &Config{}
			require.NoError(t, c.LoadExpectationsFromFile(writeConfig(t, name, content)))

			store := expectations.NewStore()
			require.NoError(t, store.AddExpectations(c.Expectations()))

			got, err := json.Marshal(store.DumpAvailableExpectations())
			require.NoError(t, err)

			wantJSON, err := json.Marshal(want)
			require.NoError(t, err)
			require.JSONEq(t, string(wantJSON), string(got))
		})
	}
}

func Test_ParseExpectations_trailingSpaceKeepsRequestJSON(t *testing.T) {
	c := &Config{}
	require.NoError(t, c.ParseExpectations([]byte(`[{"request_json":123456,"path":"/x"}]`+strings.Repeat(" ", 600))))
	require.Equal(t, "123456", string(c.Expectations()[0].RequestJSON))
}
