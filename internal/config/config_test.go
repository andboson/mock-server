package config

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseExpectations(t *testing.T) {
	c := &Config{}
	jsonData := `[
		{
			"method": "GET",
			"path": "/test",
			"status": 200,
			"mock": "response"
		}
	]`

	err := c.ParseExpectations([]byte(jsonData))
	require.NoError(t, err)
	require.Len(t, c.Expectations(), 1)
	require.NotNil(t, c.Expectations()[0].Method)
	require.Equal(t, "GET", *c.Expectations()[0].Method)
	require.NotNil(t, c.Expectations()[0].Path)
	require.Equal(t, "/test", *c.Expectations()[0].Path)
}

func TestLoadExpectationsFromFile(t *testing.T) {
	tempDir := t.TempDir()

	// JSON File
	jsonFile := filepath.Join(tempDir, "expectations.json")
	jsonData := `[{"method": "POST", "path": "/json", "status": 201}]`
	err := os.WriteFile(jsonFile, []byte(jsonData), 0o644)
	require.NoError(t, err)

	c := &Config{}
	err = c.LoadExpectationsFromFile(jsonFile)
	require.NoError(t, err)
	require.Len(t, c.Expectations(), 1)
	require.NotNil(t, c.Expectations()[0].Path)
	require.Equal(t, "/json", *c.Expectations()[0].Path)

	// YAML File
	yamlFile := filepath.Join(tempDir, "expectations.yaml")
	yamlData := `- method: PUT
  path: /yaml
  status: 202
`
	err = os.WriteFile(yamlFile, []byte(yamlData), 0o644)
	require.NoError(t, err)

	err = c.LoadExpectationsFromFile(yamlFile) // Append
	require.NoError(t, err)
	require.Len(t, c.Expectations(), 2)
	require.NotNil(t, c.Expectations()[1].Path)
	require.Equal(t, "/yaml", *c.Expectations()[1].Path)
}

func TestLoadExpectationsFromFile_YAMLName(t *testing.T) {
	yamlFile := filepath.Join(t.TempDir(), "expectations.yaml")
	yamlData := "- name: charge-declined\n  method: POST\n  path: /v1/charges\n  status: 200\n  mock: ok\n"
	require.NoError(t, os.WriteFile(yamlFile, []byte(yamlData), 0o644))

	c := &Config{}
	require.NoError(t, c.LoadExpectationsFromFile(yamlFile))
	require.Len(t, c.Expectations(), 1)
	require.Equal(t, "charge-declined", c.Expectations()[0].Name)
}

func TestLoadExpectationsFromFile_Times(t *testing.T) {
	t.Run("yaml", func(t *testing.T) {
		yamlFile := filepath.Join(t.TempDir(), "expectations.yaml")
		yamlData := "- method: GET\n  path: /limited\n  status: 500\n  mock: boom\n  times: 2\n"
		require.NoError(t, os.WriteFile(yamlFile, []byte(yamlData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(yamlFile))
		require.Len(t, c.Expectations(), 1)
		require.NotNil(t, c.Expectations()[0].Times)
		require.Equal(t, 2, *c.Expectations()[0].Times)
	})

	t.Run("json", func(t *testing.T) {
		jsonFile := filepath.Join(t.TempDir(), "expectations.json")
		jsonData := `[{"method":"GET","path":"/limited","status":500,"mock":"boom","times":2}]`
		require.NoError(t, os.WriteFile(jsonFile, []byte(jsonData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(jsonFile))
		require.Len(t, c.Expectations(), 1)
		require.NotNil(t, c.Expectations()[0].Times)
		require.Equal(t, 2, *c.Expectations()[0].Times)
	})
}

func TestLoadExpectationsFromFile_RequestHeaders(t *testing.T) {
	t.Run("yaml", func(t *testing.T) {
		yamlFile := filepath.Join(t.TempDir(), "expectations.yaml")
		yamlData := "- method: POST\n  path: /orders\n  status: 201\n  mock: ok\n  request_headers:\n    X-Tenant: acme\n    Authorization: '*'\n    X-Version: 're:^v[0-9]+$'\n    X-Optional: ''\n"
		require.NoError(t, os.WriteFile(yamlFile, []byte(yamlData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(yamlFile))
		require.Len(t, c.Expectations(), 1)
		e := c.Expectations()[0]
		require.Equal(t, map[string]string{"X-Tenant": "acme", "Authorization": "*", "X-Version": `re:^v[0-9]+$`, "X-Optional": ""}, e.RequestHeaders)
		require.NoError(t, e.Compile())
		require.True(t, e.Match("POST", "/orders", "", http.Header{"X-Tenant": {"acme"}, "Authorization": {"Bearer x"}, "X-Version": {"v2"}}))
		require.False(t, e.Match("POST", "/orders", "", http.Header{"X-Tenant": {"acme"}}))
	})

	t.Run("json", func(t *testing.T) {
		jsonFile := filepath.Join(t.TempDir(), "expectations.json")
		jsonData := `[{"method":"POST","path":"/orders","status":201,"mock":"ok","request_headers":{"X-Tenant":"acme","Authorization":"*"}}]`
		require.NoError(t, os.WriteFile(jsonFile, []byte(jsonData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(jsonFile))
		require.Len(t, c.Expectations(), 1)
		e := c.Expectations()[0]
		require.NoError(t, e.Compile())
		require.True(t, e.Match("POST", "/orders", "", http.Header{"X-Tenant": {"acme"}, "Authorization": {"Bearer x"}}))
		require.False(t, e.Match("POST", "/orders", "", http.Header{"X-Tenant": {"acme"}}))
	})
}

func TestLoadExpectationsFromFile_RequestJSON(t *testing.T) {
	t.Run("yaml", func(t *testing.T) {
		yamlFile := filepath.Join(t.TempDir(), "expectations.yaml")
		yamlData := "- method: POST\n  path: /orders\n  status: 201\n  mock: ok\n  request_json:\n    amount: 100\n    currency: usd\n"
		require.NoError(t, os.WriteFile(yamlFile, []byte(yamlData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(yamlFile))
		require.Len(t, c.Expectations(), 1)
		e := c.Expectations()[0]
		require.JSONEq(t, `{"amount":100,"currency":"usd"}`, string(e.RequestJSON))
		require.NoError(t, e.Compile())
		require.True(t, e.Match("POST", "/orders", `{"amount":100,"currency":"usd","note":"rush"}`, nil))
		require.False(t, e.Match("POST", "/orders", `{"amount":101}`, nil))
	})

	t.Run("json", func(t *testing.T) {
		jsonFile := filepath.Join(t.TempDir(), "expectations.json")
		jsonData := `[{"method":"POST","path":"/orders","status":201,"mock":"ok","request_json":{"amount":100,"currency":"usd"}}]`
		require.NoError(t, os.WriteFile(jsonFile, []byte(jsonData), 0o644))

		c := &Config{}
		require.NoError(t, c.LoadExpectationsFromFile(jsonFile))
		require.Len(t, c.Expectations(), 1)
		e := c.Expectations()[0]
		require.JSONEq(t, `{"amount":100,"currency":"usd"}`, string(e.RequestJSON))
		require.NoError(t, e.Compile())
		require.True(t, e.Match("POST", "/orders", `{"currency":"usd","amount":100}`, nil))
		require.False(t, e.Match("POST", "/orders", `{"amount":101}`, nil))
	})
}

func TestLoadExpectationsFromFile_YAMLNullLookalikes(t *testing.T) {
	for value, want := range map[string]string{
		`"null"`: `"null"`, `'~'`: `"~"`, `"Null"`: `"Null"`,
		"null": "", "~": "", // an unquoted one is still no value
	} {
		t.Run(value, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "expectations.yaml")
			require.NoError(t, os.WriteFile(file, []byte("- status: 200\n  request_json: "+value+"\n"), 0o600))

			c := &Config{}
			require.NoError(t, c.LoadExpectationsFromFile(file))
			require.Len(t, c.Expectations(), 1)
			require.Equal(t, want, string(c.Expectations()[0].RequestJSON))
		})
	}
}

func TestNewConfig_Env(t *testing.T) {
	// Setup ENV
	jsonData := `[{"method": "DELETE", "path": "/env", "status": 204}]`
	t.Setenv("EXPECTATIONS_CONFIG_JSON", jsonData)

	c, err := NewConfig()
	require.NoError(t, err)
	require.NotNil(t, c)
	require.Len(t, c.Expectations(), 1)
	require.NotNil(t, c.Expectations()[0].Path)
	require.Equal(t, "/env", *c.Expectations()[0].Path)
}

func TestNewConfig_EnvFile(t *testing.T) {
	tempDir := t.TempDir()
	jsonFile := filepath.Join(tempDir, "expectations_file.json")
	jsonData := `[{"method": "GET", "path": "/envfile", "status": 200}]`
	err := os.WriteFile(jsonFile, []byte(jsonData), 0o644)
	require.NoError(t, err)

	t.Setenv("EXPECTATIONS_FILE", jsonFile)

	c, err := NewConfig()
	require.NoError(t, err)
	require.NotNil(t, c)
	require.Len(t, c.Expectations(), 1)
	require.NotNil(t, c.Expectations()[0].Path)
	require.Equal(t, "/envfile", *c.Expectations()[0].Path)
}

func TestLoadExpectationsFromTestData(t *testing.T) {
	t.Run("json", func(t *testing.T) {
		c := &Config{}
		err := c.LoadExpectationsFromFile("../testdata/expectations.json")
		require.NoError(t, err)
		require.Len(t, c.Expectations(), 6)

		e := c.Expectations()[0]
		require.NotNil(t, e.Method)
		require.Equal(t, "GET", *e.Method)
		require.NotNil(t, e.Path)
		require.Equal(t, "/api/hello", *e.Path)
		require.Equal(t, 200, e.StatusCode)
	})

	t.Run("yaml", func(t *testing.T) {
		c := &Config{}
		err := c.LoadExpectationsFromFile("../testdata/expectations.yaml")
		require.NoError(t, err)
		require.Len(t, c.Expectations(), 6)

		e := c.Expectations()[0]
		require.NotNil(t, e.Method)
		require.Equal(t, "GET", *e.Method)
		require.NotNil(t, e.Path)
		require.Equal(t, "/api/hello", *e.Path)
		require.Equal(t, 200, e.StatusCode)
	})
}

func TestNewConfig_ProxyTarget(t *testing.T) {
	t.Setenv("PROXY_TARGET", "")
	c, err := NewConfig()
	require.NoError(t, err)
	require.Empty(t, c.ProxyTarget(), "unset PROXY_TARGET means record/proxy mode is off")

	t.Setenv("PROXY_TARGET", "https://api.example.com")
	c, err = NewConfig()
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com", c.ProxyTarget())
}

func TestNewConfig_CORSAllowOrigin(t *testing.T) {
	t.Setenv("CORS_ALLOW_ORIGIN", "")
	c, err := NewConfig()
	require.NoError(t, err)
	require.Empty(t, c.CORSAllowOrigin(), "unset CORS_ALLOW_ORIGIN means the server default applies")

	t.Setenv("CORS_ALLOW_ORIGIN", "https://dash.example")
	c, err = NewConfig()
	require.NoError(t, err)
	require.Equal(t, "https://dash.example", c.CORSAllowOrigin())
}
