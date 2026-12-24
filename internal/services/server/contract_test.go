package server

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/andboson/mock-server/pkg/client"

	"gopkg.in/yaml.v2"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nonAPIRoutes lists the mux patterns that are deliberately not part of the
// management API described by openapi.yaml, so the route <-> spec sync check
// skips them.
var nonAPIRoutes = map[string]bool{
	"/healthz":             true, // liveness probe
	"GET /openapi.yaml":    true, // serves the spec itself
	"GET /expectations-ui": true, // management UI
	"/":                    true, // mock catch-all
}

var httpVerbs = map[string]bool{
	"get": true, "put": true, "post": true, "patch": true,
	"delete": true, "head": true, "options": true, "trace": true,
}

// pathItemKeys lists the OpenAPI path-level keys that may sit alongside the
// HTTP verbs inside a path item.
var pathItemKeys = map[string]bool{
	"$ref": true, "summary": true, "description": true,
	"servers": true, "parameters": true,
}

// specOps returns the "METHOD /path" keys of every operation in openapi.yaml.
func specOps(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("openapi.yaml")
	require.NoError(t, err)
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc), "openapi.yaml must parse as YAML")
	require.NotEmpty(t, doc.Paths, "openapi.yaml must describe paths")

	ops := map[string]bool{}
	for path, item := range doc.Paths {
		for key := range item {
			require.Truef(t, httpVerbs[key] || pathItemKeys[key] || strings.HasPrefix(key, "x-"),
				"openapi.yaml path %s: %q is not an HTTP method or path-level key", path, key)
			if httpVerbs[key] {
				ops[strings.ToUpper(key)+" "+path] = true
			}
		}
	}
	return ops
}

// routeOps returns the "METHOD /path" keys of the API routes the server
// registers, minus the non-API routes.
func routeOps(t *testing.T, srv *Server) map[string]bool {
	t.Helper()
	ops := map[string]bool{}
	for _, pattern := range srv.RegisteredRoutes() {
		if nonAPIRoutes[pattern] {
			continue
		}
		ops[pattern] = true
	}
	require.NotEmpty(t, ops)
	return ops
}

// TestContract_RoutesMatchSpec fails when a registered API route has no spec
// operation, or a spec operation has no registered route.
func TestContract_RoutesMatchSpec(t *testing.T) {
	srv, _ := newTestServer(t)
	routes, spec := routeOps(t, srv), specOps(t)

	for op := range spec {
		assert.Truef(t, routes[op], "spec operation %q has no registered route", op)
	}
	for op := range routes {
		assert.Truef(t, spec[op], "registered route %q has no spec operation", op)
	}
}

// clientOps maps each public pkg/client method to the spec operation it calls.
var clientOps = map[string]string{
	"CreateExpectation":   "POST /api/expectation",
	"UpdateExpectation":   "PUT /api/expectation/{id}",
	"PatchExpectation":    "PATCH /api/expectation/{id}",
	"CheckExpectation":    "GET /api/expectation/{id}",
	"WaitForExpectation":  "GET /api/expectation/{id}",
	"RemoveExpectation":   "DELETE /api/expectation/{id}",
	"GetExpectations":     "GET /api/expectations",
	"ReplaceExpectations": "PUT /api/expectations",
	"ClearExpectations":   "DELETE /api/expectations",
	"GetHistory":          "GET /api/history",
	"GetHistoryFiltered":  "GET /api/history",
	"WaitForHistory":      "GET /api/history",
	"ClearHistory":        "DELETE /api/history",
}

// TestContract_ClientCoversSpec fails when openapi.yaml describes an operation
// clientOps gives no method for, or clientOps and the public client methods
// disagree. It checks names only, not the request a method sends.
func TestContract_ClientCoversSpec(t *testing.T) {
	spec := specOps(t)

	covered := map[string]bool{}
	for method, op := range clientOps {
		require.Truef(t, spec[op], "client method %s maps to operation %q that openapi.yaml does not describe", method, op)
		covered[op] = true
	}
	for op := range spec {
		assert.Truef(t, covered[op], "openapi.yaml operation %q has no pkg/client method", op)
	}

	// The client's surface must match clientOps in both directions: a new
	// exported method must join clientOps, and a removed one must leave it.
	typ := reflect.TypeOf(&client.Client{})
	methods := map[string]bool{}
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		methods[name] = true
		assert.Containsf(t, clientOps, name, "public client method %s is missing from clientOps", name)
	}
	for name := range clientOps {
		assert.Truef(t, methods[name], "clientOps entry %s is not a public client method", name)
	}
}
