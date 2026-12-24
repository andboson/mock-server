# Architecture

Describes the code as of commit `92ca63f` (v2.0.1). For usage, config tables and examples see [README.md](README.md); they are not repeated here.

A single-binary, in-memory HTTP mock server (Go, `net/http` only, no framework). Users register **expectations** (method/path/body/header pattern -> canned response); requests outside the server's own routes are matched against them and recorded in a **history**, with a few exceptions (see [Routing](#routing-servergo) and [Mock request lifecycle](#mock-request-lifecycle-mocks_handlergo)). A small web UI and a JSON API manage both.

## Package map

| Path | Role |
|------|------|
| `cmd/main.go` | Wiring: config -> store -> templates -> server, signal-based shutdown |
| `internal/config` | Loads expectations from `EXPECTATIONS_FILE` (`.yaml`/`.yml`/`.json`) then `EXPECTATIONS_CONFIG_JSON`, appended in that order; loads the `@file` mocks; reads `PROXY_TARGET` and `CORS_ALLOW_ORIGIN` |
| `internal/models` | `Expectation` (matching logic, regex compile, fault injection), `ExpectationPatch`, `JSONMessage` (`request_json`), `HistoryItem` / `HistoryEntry` |
| `internal/services/expectations` | `Store`: in-memory expectations + history behind one `sync.RWMutex`, blocking waits |
| `internal/services/server` | HTTP handlers: management API, mock serving, record/proxy mode, CORS, UI pages |
| `internal/services/server/openapi.yaml` | Hand-written API spec, embedded and served at `GET /openapi.yaml` |
| `internal/templates` | `//go:embed *.tmpl`: `index.tmpl` (history dashboard), `expectations.tmpl` (management UI, loaded into the dashboard's second tab; its jQuery calls the API) |
| `pkg/client` | Public Go client for the API (same root module, `github.com/andboson/mock-server/v2`) |
| `internal/testdata` | Sample expectations (JSON/YAML) used by tests, README and docker-compose |

Deps: `google/uuid`, `yaml.v2` (reads values), `yaml.v3` (strict check), `moul.io/http2curl`, `testify` (tests).

## Startup (`cmd/main.go`)

1. `config.NewConfig()`: file first, then env JSON, appended; then loads the `@file` mocks. Unknown fields, a `null` config or entry, repeated YAML keys, content after the first YAML document, an unsupported extension or an unreadable mock file -> fatal.
2. `HISTORY_LIMIT` is parsed here (not in `config`): default 1000, `0` = unlimited, invalid -> fatal.
3. `store.AddExpectations` validates each expectation, compiles its regexes and assigns a fresh UUID to those without an `id`; one that repeats an earlier `id` replaces it in place. Invalid -> fatal.
4. Templates parsed (fail fast), `server.NewServer(SERVER_ADDR_HTTP)` (default `:8081`).
5. `SetProxyTarget` turns on record/proxy mode; an invalid `PROXY_TARGET` is logged and leaves the mode off. `SetCORSAllowOrigin` sets the CORS origin.
6. SIGINT/SIGTERM -> `srv.Stop` with a 10s graceful-shutdown timeout: it answers pending waits, then drains in-flight requests; `main` returns only after that. Server has `ReadHeaderTimeout` 10s and `IdleTimeout` 120s; no `ReadTimeout`/`WriteTimeout`.

## Routing (`server.go`)

Go 1.22 `ServeMux` method+path patterns (a `GET` pattern also serves `HEAD`):

| Pattern | Handler |
|---------|---------|
| `POST /api/expectation` | add: `201`, or `200` when the supplied `id` exists and is replaced |
| `GET /api/expectation/{id}` | `{matched, matched_count}`; `?wait=` (with optional `&count=`) blocks |
| `PUT /api/expectation/{id}` | replace in full, keeping ID, position and `matched_count` |
| `PATCH /api/expectation/{id}` | merge the supplied fields, keeping the same three |
| `DELETE /api/expectation/{id}` | remove |
| `GET /api/expectations` | list, in creation order |
| `PUT /api/expectations` | replace the whole set, all or nothing; returns the new IDs |
| `DELETE /api/expectations` | clear all |
| `GET /api/history` | JSON history, in the order recorded; `?limit=`, `?since=`, `?wait=` |
| `DELETE /api/history` | clear history |
| `GET /expectations-ui` | management UI |
| `GET /openapi.yaml` | embedded OpenAPI spec |
| `/healthz` (any method) | `200`, empty body; never recorded |
| `/` (any method) | `createHTTPHandler` |

`withCORS` wraps the mux: every `/api/*` response gets CORS headers, including mocks served under `/api/`, and every `OPTIONS /api/*` is answered with `204` before routing, so it can be neither mocked nor recorded.

The catch-all serves the dashboard only when `RequestURI == "/"` exactly and method is GET (so `/?x=1` is treated as a mock request). Everything else goes to `ServeMocks`. Because `/` is method-less, an API path with an unregistered method falls through to it: `POST /api/history` is matched against the expectations like any mock request. So the README's "reserved paths can't be mocked" holds only for the registered method+path pairs above.

Create, replace and patch bodies are decoded strictly by `decodeStrict`: unknown fields, or anything but whitespace after the JSON value -> `400`; over 10 MiB (`maxRequestBodyBytes`) -> `413`. `null` as the `POST /api/expectation` or `PUT /api/expectation/{id}` body, or as the `PUT /api/expectations` body or an entry of it -> `400`.

## Mock request lifecycle (`mocks_handler.go`)

1. Body capped at 10 MiB (`MaxBytesReader`, the same `maxRequestBodyBytes`) -> `413`, not recorded.
2. Match input: for **GET** the "body" is `r.URL.Query().Encode()` (sorted, encoded), or `r.URL.RawQuery` when the query is malformed; otherwise the raw body.
3. A `HistoryItem` is built (`httputil.DumpRequest` + generated cURL via `http2curl`).
4. `store.Match(...)` under the write lock: **the newest matching expectation wins** (config-loaded ones count in load order, so API-added ones beat them; an update keeps its position); no specificity ranking. Expectations that reached their `times` cap are skipped.
5. On a match, the same `store.Match` call increments `MatchedCount` and appends the history item, so concurrent requests cannot exceed `times`. The entry exists before the response is written, delay included.
6. On a miss with record/proxy mode on, a path outside `/api/` goes to `serveProxy` (below). Otherwise the item is recorded as unmatched, except under `/api/`: those misses are treated as probes and not recorded.
7. Miss -> `404` with `X-Mock-Server: unmatched` and a plain-text body: `mock-server: no expectation matched <method> <path>`, then up to 5 near misses, newest first, by `id` (and `name`). A near miss matches method and path but not the body or headers; an expectation skipped only for its `times` cap is not one.
8. Hit -> wait `delay_ms` (cut short when the caller disconnects), then write the expectation's headers; if the headers map is empty, the request's `Accept` value becomes `Content-Type`. Status `0` -> `200`. Body is `MockResponse`.
9. Fault injection: with `error_rate`, that percentage of hits answers with the expectation's status and the rest with `200`, same body and headers; `seed` makes the sequence reproducible. `retry_after` adds `Retry-After` to `503` responses. `stream_chunks` writes the body in flushed chunks, except on injected errors.

## Record/proxy mode (`proxy.go`)

- Off unless `PROXY_TARGET` is a valid `http(s)` URL. The client has a 60s timeout and does not follow redirects. Upstream failure -> `502`, recorded as unmatched, nothing saved.
- The upstream gets `sentPath` (the client's raw path, with only invalid characters percent-encoded) joined to the target path. If joining would change it (possible for `CONNECT`, whose path `ServeMux` does not clean), the answer is `502` and nothing is sent. An exchange whose path has `%2F` is not saved.
- The response goes to the client unchanged; `newRecording` turns it into an expectation with anchored, quoted patterns for path and match input, added through `store.AddExpectation`. `store.RecordMatch` then counts the request on it and records it as matched.
- Exchanges an expectation cannot reproduce are forwarded, logged and recorded as unmatched, not saved (see the README for the list). Limits: 1 MiB request body, 10 MiB response body.
- Saved response headers drop hop-by-hop headers, `Content-Length` and `Content-Encoding` (gzip is stored decoded); credentials such as `Set-Cookie` become `[REDACTED]`.

## Matching rules (`internal/models/expectation.go`)

All of the rules below must hold.

- **Method**: case-insensitive; nil / `""` / `*` = any.
- **Path**: nil / `""` / `*` = any; otherwise exact string equality **or** an **unanchored** regex (`MatchString`) against the decoded path. Users must write `^...$` themselves.
- **Request** (body or GET query): nil / `""` / `*` = any. Only the pattern `^$` matches an empty body or query, and it matches nothing else. Otherwise: exact equality, then (GET only, when both sides parse as a query) query comparison (parameter names in any order, values of a repeated name in the same order), then unanchored regex.
- **RequestJSON** (`request_json`, instead of `request`, not both): the match input must be JSON that covers the value. Objects match as a subset, arrays need the same length and order, numbers compare by value.
- **RequestHeaders** (`request_headers`): names are case-insensitive, any value of a repeated header may match. A bare string is an exact match, `*` requires presence, `re:` marks an unanchored regex, `""` imposes nothing.
- Regexes are compiled once in `Compile()` (called by the store on add/update/patch/replace) and held in unexported fields.

## Data model

- `Expectation`: `ID` (uuid, generated unless given), `Name` (display only), `MatchedCount` (`matched_count` in JSON, starts at zero whatever the input says), `Times`, the matching fields above, `StatusCode`, `ResponseHeaders`, `MockResponse`, `DelayMS`, the fault fields (`ErrorRate`, `Seed`, `RetryAfter`, `StreamChunks`), `FileSourceOriginal` (internal: the `@path` string when file-backed).
- `ExpectationPatch`: pointer fields; nil means not supplied. `id` is accepted and ignored.
- `HistoryItem` embeds `http.Request` plus a sequential ID, original body, mock body, dump, cURL, matched flag, expectation ID and name, date. `HistoryEntry` is its JSON view (`Entry()`); `pkg/client.HistoryEntry` mirrors it by hand.
- `@file` mocks: only `config.NewConfig` reads files, once, from inside one folder (`MOCK_FILES_DIR`, else the folder of `EXPECTATIONS_FILE`, else the working directory), and stores the content in `MockResponse`; the store never reads files. `DumpAvailableExpectations` substitutes the `@path` back for display/export. The API rejects `@...` mocks except a `PUT` or `PATCH` of one expectation that repeats its existing `FileSourceOriginal`, which keeps the loaded content.

## Store and concurrency (`internal/services/expectations/store.go`)

- One `RWMutex` guards expectations (`[]*Expectation`) and history (`[]HistoryItem`).
- `AddExpectation` with an existing ID swaps the pointer in place and resets `MatchedCount`. `UpdateExpectation` and `PatchExpectation` swap it too, preserving ID and `MatchedCount`.
- `ReplaceExpectations` validates the whole list before swapping it in, with fresh IDs (supplied ones are ignored) and zero counts.
- History is capped by dropping from the front when over `historyLimit`. Item IDs keep counting across `ClearHistory`.
- `GetHistory` always returns a copy (reversed when `reverse` is true), so callers can iterate without the lock; `GetHistoryFiltered` does the same for `since`/`limit`.
- `DumpAvailableExpectations` returns value copies.
- Blocking waits (`Wait` for a match count, `WaitForHistory` for a new entry) sleep on the `changed` channel, which is closed and recreated on every match, history append, removal, clear or replacement of the set. Both share a cap of 64 blocked waiters (`503` beyond it); the handlers cap `wait` at 60s. Timeout, disconnect and shutdown end a wait with the current state and `X-Mock-Server: timed-out`; if the expectation is gone, `Wait` ends with `404`.

## Keeping the API surface in sync

The API shape is described in four places that are updated by hand: handlers (`internal/services/server`), `internal/services/server/openapi.yaml`, `pkg/client` (+ its README section), and `README.md`. Change all four together. Route-level drift (a registered route the spec omits, or a spec operation with no route) and client-method drift by name (a spec operation with no `pkg/client` method, or vice versa) are caught by the contract tests in `internal/services/server/contract_test.go`. The method-to-operation map there is written by hand: the tests do not check which request a client method actually sends.

## Build, test, CI, release

- `make build` (CGO off, `-ldflags -X=main.Version/Revision`; those vars don't exist in `main`, so they are no-ops), `make test` (`-race` + coverage), `make lint` (golangci-lint), `make fmt`, `make audit`.
- `make generate` is dead (no `go:generate` directives exist, no generated mocks package) but is still called from `make all` and from CI; remove it with the CI steps if touched.
- CI (`ContinuousIntegration.yaml`, PRs only): gofmt check, `make generate`, golangci-lint (new issues only), `make test` (`go test -race` over all packages).
- Release workflow (`Release.yaml`, on a published release or pre-release): binaries for linux, windows and darwin (amd64) + generated release notes, then the Docker Hub push. Dockerfile is multi-stage -> distroless static, runs as UID 1001.
- Go style conventions: `.github/copilot-instructions.md`.

## Known limitations / issues

- No match precedence beyond creation order (newest wins); path regexes are unanchored.
- The query of a non-GET request and the body of a GET are never matched.
- No `WriteTimeout`.
- All state is in memory, recordings included; a restart restores only config-file/env expectations.
