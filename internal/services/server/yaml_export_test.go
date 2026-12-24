package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/andboson/mock-server/v2/internal/config"
	"github.com/andboson/mock-server/v2/internal/services/expectations"
	"github.com/andboson/mock-server/v2/internal/templates"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every field, plus values YAML would choke on or change if they were written carelessly.
const yamlExportFixture = `[
{
  "name": "quotes \" 'single' back\\slash \r\n\ttab: #hash",
  "times": 3,
  "method": "POST",
  "path": "^/a: #b$",
  "request": "^\\{\"amount\": 100\\}$",
  "request_headers": {"X-Any": "*", "X-Re": "re:^v\\d+$", "X-Off": "", "yes": "null", "<<": "2024-01-01"},
  "status": 503,
  "headers": {"Content-Type": "application/json; q=1", "X-Odd": "{[&*!|>%@"},
  "mock": "nel\u0085ls\u2028ps\u2029del\u007fc1\u009fbom\ufeffend\uffff\ufffe nul\u0000 emoji 😀\n",
  "delay_ms": 5,
  "error_rate": 50,
  "seed": 9007199254740993,
  "retry_after": 7,
  "stream_chunks": 2
},
{
  "method": "",
  "request_json": {"id": 9007199254740993, "ratio": 0.1, "big": 1e+30, "emoji": "\ud83d\ude00", "slash": "a\/b", "sep": "a \u2028 b \u2029 c", "lone": "\ud800 x \udfff \\ud800",  "list": [null, true, "true", "1", {}, []], "<<": {"a": null}},
  "status": 200,
  "headers": {},
  "mock": "not a file: x@y"
},
{"request_json": null, "status": 200, "mock": ""},
{"request_json": null, "status": 200, "mock": ""},
{"status": 200, "mock": "BIG"}
]`

// Stubs for what the export code calls in the page. Like jQuery, $.get parses a
// JSON response unless the caller asks for text.
const yamlExportStubs = `
var response = require('fs').readFileSync(0, 'utf8');
var $ = {get: function(url, done, type) {
    done(type === 'text' ? response : JSON.parse(response));
    return {fail: function() {}};
}};
function showFlash() {}
function getTimestamp() {}
function downloadFile(content) { process.stdout.write(content); }
`

// exportWithNode runs the YAML export of the rendered dashboard page on an API response.
func exportWithNode(t *testing.T, apiResponse string) []byte {
	t.Helper()

	unavailable := func(reason string) {
		if os.Getenv("CI") != "" {
			t.Fatal(reason + ", which is required to test the dashboard's YAML export")
		}
		t.Skip(reason)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		unavailable("node is not installed")
	}
	if exec.CommandContext(t.Context(), node, "-e", "process.exit(JSON.rawJSON ? 0 : 1)").Run() != nil {
		unavailable("node has no JSON.rawJSON")
	}

	tpls, err := templates.NewTemplates()
	require.NoError(t, err)
	var page strings.Builder
	require.NoError(t, tpls.Tpls.ExecuteTemplate(&page, "expectations.tmpl", nil))

	_, code, found := strings.Cut(page.String(), "function exportExpectations(")
	require.True(t, found)
	code, _, found = strings.Cut(code, "function downloadFile(")
	require.True(t, found)

	cmd := exec.CommandContext(t.Context(), node, "-e",
		yamlExportStubs+"function exportExpectations("+code+"\nexportExpectations('yaml')")
	cmd.Stdin = strings.NewReader(apiResponse)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	require.NoError(t, err)

	return out
}

func apiExpectations(t *testing.T, store *expectations.Store) string {
	t.Helper()

	rr := httptest.NewRecorder()
	(&Server{store: store}).GetAllExpectationsHandler(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/expectations", nil))
	require.Equal(t, http.StatusOK, rr.Code)

	return rr.Body.String()
}

// decodeExact keeps numbers as written, so large integers are not compared as floats.
func decodeExact(t *testing.T, data string) any {
	t.Helper()

	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	var v any
	require.NoError(t, dec.Decode(&v))

	return v
}

// Strings that YAML reads as something else, or as syntax, when written carelessly.
var yamlLookalikes = []string{
	"", "null", "Null", "NULL", "~", "true", "True", "yes", "no", "on", "off", "y", "n",
	"1", "-1", "1e3", "0x1F", "010", "1_000", "1:30", ".5", ".inf", ".nan", "2001-01-01",
	"<<", "=", "-", "---", "...", "!!str x", "&a", "*a", "{}", "[]", "# x", "a: b", " a ", "|", ">",
}

// adversarialExpectations puts every lookalike in each place an expectation takes a string,
// and adds request_json scalars that are not strings.
func adversarialExpectations(t *testing.T) []map[string]any {
	t.Helper()

	var list []map[string]any
	for _, v := range yamlLookalikes {
		pattern := v
		if _, err := regexp.Compile(v); err != nil {
			pattern = regexp.QuoteMeta(v)
		}
		header := v
		if header == "" {
			header = "X-Empty" // a header needs a name
		}
		list = append(list,
			map[string]any{
				"name": v, "path": pattern, "request": pattern, "mock": v, "status": 200,
				"headers": map[string]string{header: v}, "request_headers": map[string]string{header: v},
			},
			map[string]any{"request_json": v, "status": 200},
			map[string]any{"request_json": map[string]any{v: v, "list": []any{v}}, "status": 200},
		)
	}
	for _, v := range []any{true, false, 0, 1, 0.5} {
		list = append(list, map[string]any{"request_json": v, "status": 200})
	}

	return list
}

func TestServer_DashboardYAMLExport_RoundTrip(t *testing.T) {
	store := expectations.NewStore()
	rr := httptest.NewRecorder()
	body := strings.Replace(yamlExportFixture, "BIG", strings.Repeat(`big \"line\"\n`, 200_000), 1)
	more, err := json.Marshal(adversarialExpectations(t))
	require.NoError(t, err)
	body = strings.TrimSuffix(body, "\n]") + "," + string(more[1:])
	(&Server{store: store}).ReplaceExpectationsHandler(rr,
		httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/expectations", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	exported := apiExpectations(t, store)

	file := filepath.Join(t.TempDir(), "export.yaml")
	require.NoError(t, os.WriteFile(file, exportWithNode(t, exported), 0o600))
	t.Setenv("EXPECTATIONS_FILE", file)
	t.Setenv("EXPECTATIONS_CONFIG_JSON", "")
	t.Setenv("MOCK_FILES_DIR", "")

	cfg, err := config.NewConfig()
	require.NoError(t, err)
	reloaded := expectations.NewStore()
	require.NoError(t, reloaded.AddExpectations(cfg.Expectations()))

	assert.Equal(t, decodeExact(t, exported), decodeExact(t, apiExpectations(t, reloaded)))
}
