# Architecture

Describes the code as of commit `ad2e33d`. For usage, config tables and examples see [README.md](README.md); they are not repeated here.

A single-binary, in-memory HTTP mock server (Go, `net/http` only, no framework). Users register **expectations** (method/path/body pattern -> canned response); every other request is matched against them and recorded in a **history**. A small web UI and a JSON API manage both.

## Package map

| Path | Role |
|------|------|
| `cmd/main.go` | Wiring: config -> store -> templates -> server, signal-based shutdown |
| `internal/config` | Loads expectations from `EXPECTATIONS_FILE` (`.yaml`/`.yml`/`.json`) then `EXPECTATIONS_CONFIG_JSON`, appended in that order |
| `internal/models` | `Expectation` (matching logic, regex compile), `HistoryItem` / `HistoryEntry` |
| `internal/services/expectations` | `Store`: in-memory expectations + history behind one `sync.RWMutex` |
| `internal/services/server` | HTTP handlers: management API, mock serving, UI pages |
| `internal/templates` | `//go:embed *.tmpl`: `index.tmpl` (history dashboard), `expectations.tmpl` (management UI, jQuery calling the API) |
| `pkg/client` | Public Go client for the API (same root module, `github.com/andboson/mock-server/v2`) |
| `internal/services/server/openapi.yaml` | Hand-written API spec, served at `GET /openapi.yaml` |
| `internal/testdata` | Sample expectations (JSON/YAML) used by tests, README and docker-compose |

Deps: `google/uuid`, `yaml.v2` (reads values), `yaml.v3` (strict check), `moul.io/http2curl`, `testify` (tests).

## Startup (`cmd/main.go`)

1. `config.NewConfig()`: file first, then env JSON, appended; then loads the `@file` mocks.
2. `HISTORY_LIMIT` is parsed here (not in `config`): default 1000, `0` = unlimited, invalid -> fatal.
3. `store.AddExpectations` compiles regexes and assigns a fresh UUID to those without an `id`.
4. Templates parsed (fail fast), `server.NewServer(SERVER_ADDR_HTTP)` (default `:8081`).
5. SIGINT/SIGTERM -> `srv.Stop` with a 10s graceful-shutdown timeout. Server has `ReadHeaderTimeout` 10s and `IdleTimeout` 120s; no `ReadTimeout`/`WriteTimeout`.

## Routing (`server.go`)

Go 1.22 `ServeMux` method+path patterns:

| Pattern | Handler |
|---------|---------|
| `POST /api/expectation` | add (rejects `@file` mocks) |
| `GET /api/expectation/{id}` | `{matched, matched_count}` |
| `PUT /api/expectation/{id}` | update |
| `DELETE /api/expectation/{id}` | remove |
| `GET /api/expectations` | list |
| `DELETE /api/expectations` | clear all |
| `GET /api/history` | JSON history, oldest first |
| `DELETE /api/history` | clear history |
| `GET /expectations-ui` | management UI |
| `/` (any method) | `createHTTPHandler` |

The catch-all serves the dashboard only when `RequestURI == "/"` exactly and method is GET (so `/?x=1` is treated as a mock request). Everything else goes to `ServeMocks`. Because `/` is method-less, an API path with an unregistered method falls through to the catch-all: verified that `POST /api/history` returns 404 and is recorded in history like any mock request. So the README's "reserved paths can't be mocked" holds only for the registered method+path pairs above.

## Mock request lifecycle (`mocks_handler.go`)

1. Body capped at 10 MiB (`MaxBytesReader`) -> 413. This cap applies to the mock path only; API JSON bodies are unbounded.
2. Match input: for **GET** the "body" is `r.URL.Query().Encode()` (sorted, encoded), or `r.URL.RawQuery` when the query is malformed; otherwise the raw body.
3. A `HistoryItem` is built (`httputil.DumpRequest` + generated cURL via `http2curl`), to be stored whether or not the request matches.
4. `store.Match(...)` under the write lock: **the newest matching expectation wins** (config-loaded ones count in load order, so API-added ones beat them; an update keeps its position); no specificity ranking.
5. On a match, the same `store.Match` call increments `MatchedCount` and appends the history item, so concurrent requests cannot exceed `times`.
6. Response: miss -> `404`, empty body. Hit -> expectation headers; if the headers map is empty, the request's `Accept` value becomes `Content-Type`. Status `0` -> `200`. Body is `MockResponse`.

## Matching rules (`internal/models/expectation.go`)

- **Method**: case-insensitive; nil / `""` / `*` = any.
- **Path**: nil / `""` / `*` = any; otherwise exact string equality **or** an **unanchored** regex (`MatchString`). Users must write `^...$` themselves.
- **Request** (body or GET query): nil / `""` / `*` = any. Only the pattern `^$` matches an empty body or query, and it matches nothing else. Otherwise: exact equality, then (GET only, when both sides parse as a query) order-insensitive query comparison, then regex.
- Regexes are compiled once in `Compile()` (called by the store on add/update) and held in unexported fields.

## Data model

- `Expectation`: `ID` (uuid, generated unless given), `MatchedCount` (`matched_count` in JSON, always starts at zero), `Method/Path/Request` (`*string`), `StatusCode`, `ResponseHeaders`, `MockResponse`, `FileSourceOriginal` (internal: the `@path` string when file-backed).
- `HistoryItem` embeds `http.Request` plus original body, mock body, dump, cURL, matched flag, expectation ID, date. `HistoryEntry` is its JSON view (`Entry()`); `pkg/client.HistoryEntry` mirrors it by hand.
- `@file` mocks: only `config.NewConfig` reads files, once, from inside one folder (`MOCK_FILES_DIR`, else the folder of `EXPECTATIONS_FILE`, else the working directory), and stores the content in `MockResponse`; the store never reads files. `DumpAvailableExpectations` substitutes the `@path` back for display/export. The API rejects `@...` mocks except a PUT or PATCH that repeats the expectation's existing `FileSourceOriginal`, which keeps the loaded content.

## Store and concurrency (`internal/services/expectations/store.go`)

- One `RWMutex` guards expectations (`[]*Expectation`) and history (`[]HistoryItem`).
- `UpdateExpectation` swaps the pointer, preserving ID and `MatchedCount`.
- History is capped by dropping from the front when over `historyLimit`.
- `GetHistory` always returns a copy (reversed when `reverse` is true), so callers can iterate without the lock.
- `DumpAvailableExpectations` returns value copies.

## Keeping the API surface in sync

The API shape is described in four places that are updated by hand: handlers (`internal/services/server`), `internal/services/server/openapi.yaml`, `pkg/client` (+ its README section), and `README.md`. Change all four together. Route-level drift (a registered route the spec omits, or a spec operation with no route) and client-method drift by name (a spec operation with no `pkg/client` method, or vice versa) are caught by the contract tests in `internal/services/server/contract_test.go`. The method-to-operation map there is written by hand: the tests do not check which request a client method actually sends.

## Build, test, CI, release

- `make build` (CGO off, `-ldflags -X=main.Version/Revision`; those vars don't exist in `main`, so they are no-ops), `make test` (`-race` + coverage), `make lint` (golangci-lint), `make fmt`, `make audit`.
- `make generate` is dead (no `go:generate` directives exist, no generated mocks package) but is still called from `make all` and from CI; remove it with the CI steps if touched.
- CI (`ContinuousIntegration.yaml`, PRs only): gofmt check, `make generate`, golangci-lint, `make test` (`go test -race` over all packages except cmd/mocks/generated).
- Release workflow: binaries + changelog + Docker Hub push. Dockerfile is multi-stage -> distroless static, runs as UID 1001.
- Go style conventions: `.github/copilot-instructions.md`.

## Known limitations / issues

- No match precedence beyond creation order (newest wins); path regexes are unanchored.
- API request bodies have no size limit; no `WriteTimeout`.
- All state is in memory; a restart restores only config-file/env expectations.
