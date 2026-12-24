# Mock Server

A simple, configurable HTTP mock server written in Go. It enables you to define request expectations and their corresponding responses using configuration files (YAML/JSON) or environment variables. It also provides a web interface to view request history.

## Features

- **Flexible Matching**: Match requests by HTTP Method, Path (Regex supported), Body (Regex or JSON subset supported), and Request Headers (exact, presence or regex). For GET requests, the query is matched against the request pattern.
- **Custom Responses**: Define the Status Code, Headers, and Body for matched requests.
- **Match Tracking**: Track how many times each expectation has been matched via the `matched_count` field.
- **Request History**: View a log of received requests, including timestamps, remote addresses, matching status, and the mock response that was returned.
  - **Visual Match Status**: Color-coded badges (green for matched, red for unmatched) make it instantly clear which requests found matching expectations.
- **Copy cURL**: Easily copy the cURL command for any received request from the history dashboard.
- **Web Interface**: Dashboard with two tabs:
  - **Request History**: View all received requests with timestamps, match status indicators, cURL commands, and responses.
  - **Expectations Management**: View, add, edit, and delete expectations on the fly through a user-friendly interface.
- **Export Expectations**: Download all configured expectations as JSON or YAML files for backup, sharing, or version control.
- **Smart Content-Type**: Automatically uses the request's `Accept` header as `Content-Type` when no response headers are specified.
- **Configurable**: Load expectations via JSON/YAML files or Environment Variables.
- **REST API**: Manage and check expectations dynamically via a RESTful API.

## Configuration

The server is configured using Environment Variables:

| Variable | Description | Default |
|----------|-------------|---------|
| `SERVER_ADDR_HTTP` | Address and port to listen on. | `:8081` |
| `EXPECTATIONS_FILE` | Path to a JSON or YAML file containing expectations. | - |
| `EXPECTATIONS_CONFIG_JSON` | JSON string containing expectations (useful for single-line config). | - |
| `HISTORY_LIMIT` | Maximum number of requests kept in the history (oldest dropped first). `0` means unlimited. | `1000` |
| `MOCK_FILES_DIR` | The only folder `@` mock files may be loaded from. | folder of `EXPECTATIONS_FILE`, else the working directory |
| `PROXY_TARGET` | Base URL of a real upstream (e.g., `https://api.example.com`). When set, unmatched requests are forwarded to it and the response is recorded as a new expectation, with some exceptions. Off when unset. See [Record/Proxy mode](#recordproxy-mode). | - |
| `CORS_ALLOW_ORIGIN` | `Access-Control-Allow-Origin` value sent on `/api/*` responses. Mock responses never get CORS headers. | `*` |

The expectations file must end in `.json`, `.yaml` or `.yml`. The server refuses to start, with an error naming the source, when an expectation has an unknown field (for example `body` instead of `mock`), a YAML file repeats a key, or the file has another extension. It also refuses a config that is only `null` (or `~` in YAML), a `null` entry (a bare `-` in YAML; the error gives its index, counted from 0) and a YAML file with content after its first document. An empty YAML file, or one with only comments, holds no expectations, and an entry written as `{}` matches every request. The output of `GET /api/expectations` and the dashboard's JSON and YAML exports load as they are: `id` is kept and `matched_count` starts at zero. The YAML export has limits: a `request_json` number that a 64-bit integer or float cannot hold exactly loads changed (one too large for a float, such as `1e400`, becomes a string); an object key or header name over 1024 characters makes the file fail to load; and a browser without `JSON.rawJSON` rounds integers beyond 2^53.

Request bodies over 10 MiB are rejected with `413`.

### Expectation Format

Each expectation is an object with the following fields:

- `name`: Optional display-only label (e.g., "charge-declined"). Shown in listings, history, the dashboard and exports; never used for matching, and duplicates are allowed.
- `method`: HTTP Method (e.g., "POST", "GET"). Leave empty or omit to match any method.
- `path`: URL path to match. Supports Regex (e.g., `^/api/v1/user/\d+$`). Use `*` or leave empty to match any path.
- `request`: Regex to match against the request body. If empty or `*`, matches any body. `^$` matches only an empty body (for GET: no query parameters); every other pattern needs a non-empty one.
  - For GET requests: the query is matched against this pattern (e.g., `foo=bar&baz=qux`). A well-formed query is first URL-encoded and sorted by parameter name, keeping the order of a repeated parameter's values; a malformed one is matched as sent. A pattern written as a query, such as `limit=10&q=test`, can list the names in any order.
- `request_json`: Optional JSON value for subset matching of the request body: every key in the expectation must be present in the body with a matching value. Objects match recursively (extra keys in the body are ignored), arrays must have the same length and order (their elements are matched recursively), numbers compare by value (`1` matches `1.0`), and `null` matches only `null`. A body that is not valid JSON never matches. Cannot be combined with `request`: the API rejects both being set with `400`. Honored in startup config files (YAML and JSON) as well.
- `request_headers`: Optional map of request header names to match rules; every entry must match (AND). Header names compare case-insensitively. Rules: a bare string is an exact match of the header value; `*` requires the header to be present (value unconstrained); a `re:` prefix marks a regex matched against the value (e.g. `re:^v[0-9]+$`); an empty string means the header is not required (no constraint, a missing header passes). A header missing from the request fails the match unless its rule is `""`. When a header carries several values, the rule is satisfied if any value matches. Absent or empty map means no header constraint. Honored in startup config files (YAML and JSON) as well.
- `times`: Optional integer, at least 1. The expectation answers at most this many requests; after that it is skipped and the next match answers (e.g. a `500` with `times: 2` on top of a `200`: fail twice, then succeed). Unset means unlimited.
- `status`: HTTP Status Code to return (e.g., 200, 404). Defaults to 200 if not specified.
- `headers`: Map of HTTP headers to include in the response.
  - If the `headers` map is empty or omitted entirely, the server automatically uses the request's `Accept` header as the `Content-Type` in the response.
- `delay_ms`: Optional delay in milliseconds before the response is written, to simulate a slow upstream. Range 0–60000; values outside it are rejected (`400` via the API, load error from a file). The request is recorded in the history before the delay starts.
- `error_rate`: Optional integer 0–100 (percent). When > 0, each matching request independently answers with `status` at that probability; every other request gets the normal mock response (200). Requires a non-2xx `status`; `error_rate` > 0 with a 2xx (or default) status is rejected, as are values outside 0–100.
- `seed`: Optional integer. Seeds the error/non-error sequence of that expectation, so the same sequence repeats across server restarts; when unset, the decisions are random.
- `retry_after`: Optional non-negative integer of seconds, sent as the `Retry-After` header on `503` responses (`0` omits the header). `0` is a no-op on any status; any value above `0` requires `status: 503`, and negative values are rejected.
- `stream_chunks`: Optional integer 0–1000. `0` (the default) writes the mock body in a single write; values 1–1000 write it in N roughly equal chunks with a flush between them, for SSE and chunked-transfer handling; negative values or values above 1000 are rejected. Injected `error_rate` responses are always written normally, never streamed.
- `mock`: The response body string. Can start with `@` to load from a file (e.g. `@/path/to/response.json`). File references (`@...`) are only honored in the startup config and read once, at startup. The file must be inside the folder of `EXPECTATIONS_FILE` (the working directory when only `EXPECTATIONS_CONFIG_JSON` is set), or inside `MOCK_FILES_DIR` when that is set; a path that leads outside, also through `..` or a symlink, stops startup, and so does a symlink with an absolute target. Relative paths start from the working directory. The REST API rejects file references, except when re-saving an unchanged file-backed expectation, which keeps the content loaded at startup.

#### Match precedence

When several expectations match a request, the **newest** one wins. Expectations loaded from config count in load order (`EXPECTATIONS_FILE`, then `EXPECTATIONS_CONFIG_JSON`), so one added through the API overrides a broader one from config. Updating an expectation keeps its position.

#### Unmatched requests

A request no expectation matches gets `404` with the header `X-Mock-Server: unmatched` and a plain-text body, e.g. `mock-server: no expectation matched POST /v1/charges`. If some expectations match the method and path but not the body or headers, up to 5 of them (newest first) are listed by `id`, with their `name` when they have one (their regex is not shown). The request is still recorded in the history.

#### Record/Proxy mode

> **Warning:** this mode is off by default and forwards **real traffic** to the upstream you name. Only point `PROXY_TARGET` at an environment you are allowed to hit.

With `PROXY_TARGET` set, a request that no expectation matches is forwarded to that single upstream (method, path, query, headers, body) and the response is returned to the client as-is (redirects are not followed). The recorded response is saved as a new expectation that matches exactly that request: same method, path and body (JSON bodies as exact text), or for GET the same query, with parameter names in any order and the values of a repeated parameter in the same order (a malformed query only as sent). Repeating the request receives the recorded response instead of hitting the upstream again. Gzip responses are saved decoded.

The path is forwarded as the client wrote it, after any path in `PROXY_TARGET`; only characters a URL cannot carry, such as `|`, `"`, `{` or raw non-ASCII, are percent-encoded. The server first redirects a path with dot segments or `//` to its cleaned form; in a path with a character such as `|`, `%2F` and `%2E` count as `/` and `.` there, so `/a|%2F..%2Fb` is redirected to `/b`. A `CONNECT` request whose path would change when joined to `PROXY_TARGET` (dot segments or `//`) gets `502`.

Some exchanges are never saved, and the log says why: a `206` (partial content) or `304` (not modified) response, a path with an encoded slash (`%2F` or `%2f`), a non-GET request with a query string, a GET with a body, a request body that is over 1 MiB or not text, and a response that is over 10 MiB, is not text (images, for example), has a header that is not text, uses a `Content-Encoding` other than gzip, or starts with `@` (an export of it would be read as a file path). They are forwarded each time unless an expectation matches them, and matching ignores some differences: the query of a non-GET request and the body of a GET, so a recording of the same request without one still answers, and the escaping of the path, so a recording of `/a/b` also answers `/a%2Fb`. The same holds between recordings: one of `/a%40b` also answers `/a@b` and the other way round, even if the upstream tells the two apart.

`/api/` management paths are never proxied; if the upstream is unreachable, the client gets `502` and nothing is saved.

Redaction applies **only to saved expectations**: `Authorization`, `Cookie`, `Set-Cookie`, `Proxy-Authorization` and `X-Api-Key` response headers are stored as `[REDACTED]`, and hop-by-hop headers, `Content-Length` and `Content-Encoding` (bodies are saved decoded) are dropped. The live response is returned unmodified. Request paths, `GET` queries, request bodies, response bodies and the remaining response headers may carry secrets and are stored in full.

#### Example `expectations.yaml`

```yaml
- method: POST
  path: /test/.*
  status: 200
  headers:
    Content-Type: application/json
  mock: '{"foo": "bar"}'
  
- method: POST
  path: /test2/.*
  status: 200
  headers:
    Content-Type: application/json
  mock: "@/app/data/test_response.json"
```

#### GET Requests and Query Parameters

For GET requests, the query is matched against the `request` field (a well-formed one is URL-encoded first). This allows you to match specific query parameter patterns:

```yaml
- method: GET
  path: /api/search
  request: "q=test&limit=10"
  status: 200
  headers:
    Content-Type: application/json
  mock: '{"results": []}'
```

The above expectation will match requests like:
- `GET /api/search?q=test&limit=10`
- `GET /api/search?limit=10&q=test` (parameter names can come in any order)

You can also use regex patterns for flexible matching:

```yaml
- method: GET
  path: /api/users
  request: "id=\\d+"
  status: 200
  mock: '{"user": "data"}'
```

This matches any GET request to `/api/users` whose encoded query has `id=` followed by a digit.

#### JSON Body Matching

Instead of a regex, match the request body as a JSON subset with `request_json`:

```yaml
- method: POST
  path: /v1/charges
  request_json:
    amount: 100
    currency: usd
  status: 201
  mock: '{"id": "ch_1"}'
```

This matches any JSON body that carries at least these keys with matching values: extra keys are ignored, objects match recursively, arrays need the same length and order, and numbers compare by value. `request_json` cannot be combined with `request` - setting both is rejected with `400`.

#### Header Matching

Tell scenarios apart by request headers (auth, tenant, API version) with `request_headers`:

```yaml
- method: POST
  path: /v1/charges
  request_headers:
    X-Tenant: acme
    Authorization: '*'
    X-Api-Version: 're:^v[0-9]+$'
  status: 201
  mock: '{"id": "ch_1"}'
```

Every entry must match: a bare string is an exact match of the header value, `*` requires the header to be present, `re:<regex>` matches the value against a regex, and `""` means the header is not required. Header names compare case-insensitively; a header missing from the request fails the match unless its rule is `""`; when a header repeats, any value matching satisfies the rule. Quote YAML values like `*` or `re:...`.

  

## Running the Server

```bash
# Using go run
SERVER_ADDR_HTTP=:8080 EXPECTATIONS_FILE=./internal/testdata/expectations.json go run cmd/main.go

# Or with docker
docker run -p 8081:8081 -e SERVER_ADDR_HTTP=":8081" -e EXPECTATIONS_FILE="/app/data/expectations.yaml" -v $(pwd)/internal/testdata:/app/data:ro andboson/mock-server:latest
```


## Docker Compose

You can easily run the mock server using Docker Compose. A `docker-compose.yaml` file is provided in the root directory.

1.  Ensure you have Docker and Docker Compose installed.
2.  (Optional) Edit `internal/testdata/expectations.yaml` or create your own expectations file and update the volume mapping in `docker-compose.yaml`.
3.  Run the server:

    ```bash
    docker compose up
    ```

    The server will start on port `8081`.

## Parallel Isolation

The server keeps one global set of expectations and one request history. Point several parallel test shards (or agents) at the same instance and they share that state: one shard's setup — or any `DELETE /api/expectations` — wipes expectations the other shards still rely on.

The supported pattern for parallel runs is one mock-server instance per agent or shard, each with its own ephemeral host port:

```bash
# Host port 0 asks Docker for a free port; the container keeps its
# default listen address :8081 (override with SERVER_ADDR_HTTP).
docker run -d -p 0:8081 andboson/mock-server:latest

# Read the assigned host port back, e.g. 0.0.0.0:49153
docker port <container> 8081
```

Point each shard's client or tests at `http://localhost:<assigned-port>`. Every instance then has its own expectations and history, so parallel runs can't clobber each other's state.

> **Possible future option (not planned):** header-scoped sessions — an `X-Mock-Session`-style header scoping expectations and history per session — would let parallel shards share a single instance. This is deliberately skipped until someone actually needs shared-instance isolation.

## Web Interface

The mock server provides a web-based dashboard at the root URL (`http://localhost:8081/`) with two main tabs:

### Request History Tab

View all incoming HTTP requests with:
- Request timestamp
- **Visual match status**: Color-coded badges showing whether each request was matched (green ✓) or unmatched (red ✗)
- Remote address
- HTTP method, path, and headers
- Request and response bodies
- Copy cURL command button for easy reproduction

### Expectations Management Tab

Manage mock expectations through an intuitive interface:

#### View Expectations
- See all configured expectations with their matching criteria
- View match count for each expectation
- Display request patterns, response codes, headers, and mock responses

#### Add New Expectations
Click the "Add New Expectation" button to create a new expectation with:
- **Method**: Select HTTP method (GET, POST, PUT, PATCH, DELETE) or leave empty for any method
- **Path Pattern**: Regex pattern to match request paths (e.g., `/api/users/.*`)
- **Request Pattern**: Regex pattern to match request body content
- **Status Code**: HTTP status code to return (default: 200)
- **Response Headers**: JSON object with custom headers
- **Response Body**: Mock response content

#### Edit Expectations
Modify existing expectations directly from the UI:
- Click the "Edit" button on any expectation card
- The form will populate with the current values
- Make your changes and click "Update Expectation"
- The expectation ID and match count are preserved during edits

#### Delete Expectations
Remove expectations that are no longer needed with the delete button.

#### Export Expectations
Download all configured expectations for backup, sharing, or version control:
- **Export JSON**: Download expectations as a formatted JSON file with timestamp (e.g., `expectations_20260207_143025.json`)
- **Export YAML**: Download expectations as a YAML file with timestamp (e.g., `expectations_20260207_143025.yaml`)
- Files are automatically named with the current date and time
- Empty expectation lists show a warning message

The expectations tab automatically refreshes when you switch to it, ensuring you always see the current state of your mock configuration.

## API

The server provides a REST API to manage expectations dynamically.

### Endpoints

- `POST /api/expectation`: Add a new expectation.
- `GET /api/expectation/{id}`: Check if an expectation was matched. Returns `{"matched": boolean, "matched_count": integer}` indicating whether the expectation was ever matched and how many times. With `?wait=<duration>` (and optionally `?count=<n>`, default 1) it blocks until the expectation matched `count` times in total - see [Waiting for asynchronous calls](#waiting-for-asynchronous-calls).
- `PUT /api/expectation/{id}`: Replace an existing expectation in full: the body replaces the whole expectation, so fields it omits are reset to their zero values; the ID and match count are preserved.
- `PATCH /api/expectation/{id}`: Merge the fields supplied in the body into an existing expectation; fields the body omits keep their stored values. The ID and match count are preserved. A field can be changed but not removed: `null` counts as omitted, so to drop `times`, `seed`, `request` or `request_json` use `PUT`.
- `DELETE /api/expectation/{id}`: Remove an expectation.
- `GET /api/expectations`: Get all registered expectations (includes `matched_count` for each).
- `DELETE /api/expectations`: Remove all expectations.
- `PUT /api/expectations`: Replace all expectations with the JSON array in the body (the format the dashboard exports). Each expectation gets a fresh ID and match count, and any `id` in the input is ignored; the new IDs are returned in input order. An empty array clears the set. Entries already in `GET /api/history` keep their old `expectation_id`, which no longer exists after a replace.
- `GET /api/history`: Get received requests as JSON in the order they were recorded, oldest first; in record/proxy mode a forwarded request is recorded once the upstream has answered, so it can follow requests with a later `date`. Each entry has `id` (a monotonic id assigned when the entry was recorded; it keeps counting across `DELETE /api/history`, so a caller can assert "nothing new since id N" without timestamp comparison), `method`, `path`, `query`, `headers`, `body`, `matched`, `expectation_id` and `expectation_name` (the expectation that answered it, if any), `response` and `curl`. Capped by `HISTORY_LIMIT`. Optional params: `limit=N` returns only the last N recorded entries (oldest first), `since=<RFC3339>` only entries whose `date` (when the request arrived) is strictly after that instant; with both, `since` filters first, then `limit` takes the last N recorded. Unknown query parameters, a non-positive `limit`, a malformed `since` or a malformed `wait` are rejected with `400`. Optional `wait=<duration>` blocks until the history holds a request that arrived strictly after `since` (no `since`: after the wait itself was received) - see [Waiting for asynchronous calls](#waiting-for-asynchronous-calls).
- `DELETE /api/history`: Clear the request history (the `id` counter keeps counting).
- `GET /healthz`: Returns `200` whenever the server is serving - the health probe to point an orchestrator or an agent at.

Paths under `/api/expectation`, `/api/expectations` and `/api/history` are reserved for this API and can't be mocked.

Probe traffic is never recorded in the request history or the dashboard: `GET /healthz`, `GET /openapi.yaml` and requests to `/api/*` paths that match no registered route are excluded (other methods on `/healthz` are answered too). Health checks and spec fetches would otherwise show up as unmatched entries, indistinguishable from real application traffic; paths that merely look similar (`/healthzfoo`, `/apixyz`) are still recorded and can match expectations.

`POST`, `PUT` and `PATCH` accept only the fields listed under [Expectation Format](#expectation-format), plus `id`, a UUID that is ignored, so that an exported expectation can be sent back. An unknown field, anything but whitespace after the JSON, an invalid regex or a file mock response that can't be loaded returns `400` with the reason. So does `null` as the body of `POST /api/expectation` or `PUT /api/expectation/{id}`, or as the body or an entry of `PUT /api/expectations`.

### Waiting for asynchronous calls

Webhooks, queues and background jobs call the upstream after the triggering action returns, so `GET /api/expectation/{id}?wait=10s&count=1` blocks until the expectation matched `count` times in total (default 1, counted since creation) instead of sleeping in a loop. `wait` is a Go duration like `10s` or `500ms`, at most 60s; a bare number is rejected (a unit is required). A wait is released when a matching request is received - before its `delay_ms` - and the history entry is already written when it returns. Removing, clearing or replacing the expectation ends the wait with `404`; updating it keeps waiting.

If the wait ends without reaching `count` (deadline or server shutdown) the response is `200` with the usual body plus `"timed_out": true` and the header `X-Mock-Server: timed-out`. `matched` keeps meaning `matched_count > 0`, so check `timed_out`, not `matched`, to know whether the wait succeeded. At most 64 waits block at once; the next request that would block gets `503`. A shorter `http.Client.Timeout` (or the Go client's `timeout` argument) cuts the wait off earlier.

`GET /api/history?since=<RFC3339>&wait=10s` waits for the other shape of asynchronous call: a request that arrived without - or against - any expectation, so there is no expectation ID to wait on. It blocks until a request that arrived strictly after `since` is in the history (no `since`: strictly after the wait itself was received) and answers with the matching entries and no header. When the window elapses it answers `200` with the header `X-Mock-Server: timed-out` and an empty array, which means **the history holds no request that arrived** in the window, which is how "this call must not happen" becomes testable without a `sleep`. The history leaves out some requests, such as unmatched ones under `/api/`, so an empty array says nothing about those (see [what the history leaves out](docs/agent-scenarios.md#what-the-history-leaves-out)). In record/proxy mode a forwarded request is recorded only once the upstream has answered, so it can still be missing when the window ends. `wait` follows the same rules: a Go duration, at most 60s, malformed or non-positive values rejected with `400`, the same shared cap of 64 concurrent waiters (`503`), and a disconnect or server shutdown releases the wait.

```bash
# wait up to 10s for a webhook after triggering the flow; exit 1 if none comes
curl -sf "http://localhost:8081/api/history?since=$(date -u +%Y-%m-%dT%H:%M:%SZ)&wait=10s" | jq -e 'length > 0' >/dev/null \
  || { echo "webhook never arrived"; exit 1; }
```

### OpenAPI Specification

An OpenAPI 3.0 specification is served by the running server at `GET /openapi.yaml`, and lives in the repository at `internal/services/server/openapi.yaml` (embedded at build time, so the served copy is always the repo's file). You can use it with tools like Swagger UI or Postman to interact with the API.

## Using with AI agents

An agent pointed only at a running server URL can discover and drive the whole API with `curl`:

- `GET /openapi.yaml` returns the OpenAPI 3.0 spec.
- `GET /healthz` returns `200` while the server is serving - use it to wait for startup; probe traffic is kept out of the history (see [Endpoints](#endpoints)).
- `GET /api/expectations` lists the registered expectations.

For concrete situations with commands to copy (retries, timeouts, webhooks, recording, streaming, parallel agents), see [Scenarios for AI agents](docs/agent-scenarios.md).

Field-name cheat sheet (the fields agents get wrong):

| Field | Meaning |
|-------|---------|
| `request` | Regex matched against the **request body** |
| `mock` | The **response body** returned on a match |
| `status` | The **response status code** to return |

The loop for one scenario, against `http://localhost:8081`:

1. **Discover** - start with no expectations, run the flow, read the unmatched requests from the history:

```bash
curl -s http://localhost:8081/api/history | jq '[.[] | select(.matched == false)]'
```

2. **Arrange** - create expectations for the scenario (happy path, 4xx/5xx, slow upstream):

```bash
curl -s -X POST http://localhost:8081/api/expectation \
  -H 'Content-Type: application/json' \
  -d '{"method": "POST", "path": "^/v1/charges$", "request": "\"currency\":\\s*\"usd\"", "mock": "{\"id\": \"ch_1\"}", "status": 201}'
```

3. **Act** - run the e2e suite or drive the UI in a browser:

```bash
curl -s -X POST http://localhost:8081/v1/charges -d '{"currency": "usd"}'
```

4. **Assert** - check that the upstream was called, how often and with what payload:

```bash
curl -s http://localhost:8081/api/history | jq '.[] | {method, path, body, matched}'
```

or block until one expectation matched:

```bash
curl -s 'http://localhost:8081/api/expectation/<id>?wait=10s&count=1'
```

5. **Reset** - clear everything before the next scenario:

```bash
curl -s -X DELETE http://localhost:8081/api/expectations
curl -s -X DELETE http://localhost:8081/api/history
```

6. **Persist** - export the working expectations into the repo for CI:

```bash
curl -s http://localhost:8081/api/expectations > expectations.json
```

No MCP wrapper is planned: `curl` plus the served spec covers the same job with nothing extra to install or maintain.

## Go Client

The project includes a Go client library in `pkg/client` for interacting with the mock server programmatically. This is particularly useful for integration tests where you need to dynamicall set up expectations.

### Installation

```bash
go get github.com/andboson/mock-server/v2/pkg/client@latest
```

### Usage Example

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/andboson/mock-server/v2/pkg/client"
)

func main() {
	// Initialize the client
	c := client.New("http://localhost:8081", nil)
	ctx := context.Background()

	// Create an expectation
	exp := client.ExpectationCreate{
		Method:       "GET",
		Path:         "/api/data",
		StatusCode:   200,
		MockResponse: `{"status": "ok"}`,
	}

	idResp, err := c.CreateExpectation(ctx, exp)
	if err != nil {
		log.Fatalf("Failed to create expectation: %v", err)
	}
	fmt.Printf("Expectation created with ID: %s\n", idResp.ID)

	// Check if expectation was matched
	status, err := c.CheckExpectation(ctx, idResp.ID)
	if err != nil {
		log.Fatalf("Failed to check status: %v", err)
	}
	fmt.Printf("Matched: %v, Match Count: %d\n", status.Matched, status.MatchedCount)
}
```

Between tests, `c.GetHistory(ctx)` returns the requests the server received, and `c.ClearHistory(ctx)` / `c.ClearExpectations(ctx)` reset it.

`c.UpdateExpectation(ctx, id, exp)` replaces the whole expectation, so fields left out of `exp` reset to their zero values; `c.PatchExpectation(ctx, id, patch)` merges only the fields `patch` supplies (`nil` fields are left out), keeping the stored values for the rest.

To wait for an asynchronous call instead of polling, use `c.WaitForExpectation(ctx, id, timeout, count)`:

```go
status, err := c.WaitForExpectation(ctx, idResp.ID, 10*time.Second, 1)
if err != nil {
	log.Fatalf("Failed to wait: %v", err)
}
if status.TimedOut {
	log.Fatalf("Expectation not matched in time (matched %d times)", status.MatchedCount)
}
```

A timeout is not an error: check `status.TimedOut`, not `status.Matched`. A shorter `http.Client.Timeout` cuts the wait off earlier.

To wait for a request instead of an expectation - or confirm none arrives - use `c.WaitForHistory(ctx, filter, timeout)`:

```go
res, err := c.WaitForHistory(ctx, client.HistoryFilter{Since: triggerTime}, 10*time.Second)
if err != nil {
	log.Fatalf("Failed to wait: %v", err)
}
if res.TimedOut {
	log.Fatalf("No request in the window (got %d entries)", len(res.Entries))
}
```

A timeout is not an error: check `res.TimedOut`. An empty `res.Entries` with `TimedOut` set means the history holds no request that arrived in the window; in record/proxy mode, one still waiting for the upstream is not there yet. A shorter `http.Client.Timeout` cuts the wait off earlier.


