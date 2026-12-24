# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.0.1] - 2026-12-25

### Fixed
- `request_json` no longer matches a body with a stray `]` or `}` after its JSON value, such as `{"a":1}]`
- `GET /api/history?since=`, with or without `wait`, no longer returns entries dated at or before `since`. In record/proxy mode a slow request is recorded after later ones and could be returned. The order of the list is unchanged
- `request_json: null` in a YAML expectations file matches only a `null` body, as in JSON; `null`, `~` and an empty `request_json:` were ignored. A file that loaded before may now match differently: such an expectation no longer accepts any body, and the server no longer starts when it also has `request`. To keep accepting any body, leave `request_json` out
- The values of a repeated `GET` query parameter are compared one by one. They were joined first, so `request: "a=1&a=23"` also answered `?a=12&a=3`
- Record/proxy mode no longer saves `206` and `304` responses; they are forwarded, with the reason in the log. A saved one also answered plain requests for the same path. Delete recordings saved earlier from a `206` or `304` and record the path again with a plain request
- The dashboard's YAML export keeps every expectation field and quotes its values; it dropped fields such as `id`, `times` and `request_json`, and some patterns and header values made a file that did not load. The file is now written in YAML's JSON-like (flow) style
- A YAML expectations file with `request_json: "null"` or `"~"` (quoted) failed to load; it now loads as that string
- Record/proxy mode forwards an escaped path as the client sent it: `/100%25` went to `/` and `/a%2Fb` to `/a/b`. Only characters a URL cannot carry, such as `|`, are percent-encoded on the way. A path with an encoded slash (`%2F`) is no longer saved, because matching cannot tell it from a literal one. A `CONNECT` request whose path has dot segments or `//` now gets `502`; it was forwarded as a cleaned, different path. Recordings made by earlier versions for escaped paths may hold the answer of another URL: record them again

## [2.0.0] - 2026-12-24

First stable 2.x release. It contains everything listed under 2.0.0-rc.1 and 2.0.0-rc.2 below, and these changes since rc.2.

### Changed
- **Breaking:** the server no longer starts when `EXPECTATIONS_FILE` or `EXPECTATIONS_CONFIG_JSON` is only `null` (or `~` in YAML), or has a `null` entry (a bare `-` in YAML). A `null` config loaded nothing, and a `null` entry answered every request with an empty `200`; write `{}` for an entry that matches every request
- **Breaking:** the server no longer starts when a YAML expectations file has content after its first document (`---`); the extra documents were silently ignored
- **Breaking:** `POST /api/expectation` and `PUT /api/expectation/{id}` with `null`, and `PUT /api/expectations` with a `null` entry, answer `400` and change nothing; they stored an expectation that answered every request
- **Breaking:** `POST /api/expectation`, `PUT` and `PATCH /api/expectation/{id}` answer `400` when anything but whitespace follows the JSON value and `413` for a body over 10 MiB, and change nothing; the extra data was ignored and the size was not limited. `PUT /api/expectations` now also refuses a stray `]` or `}` after the array, and counts whitespace after it towards the 10 MiB

## [2.0.0-rc.2] - 2026-12-24

### Changed
- **Breaking:** the server no longer starts when `EXPECTATIONS_FILE` or `EXPECTATIONS_CONFIG_JSON` has an unknown field, a YAML file repeats a key, or the file extension is not `.json`, `.yaml` or `.yml` (any letter case); these mistakes were silently ignored
- **Breaking:** `@` mock files load only from inside the folder of `EXPECTATIONS_FILE` (the working directory when only `EXPECTATIONS_CONFIG_JSON` is set); the server no longer starts when one is outside it, also through `..` or a symlink. Set the new `MOCK_FILES_DIR` to use another folder
- `@` files are read once, at startup: re-saving a file-backed expectation through the API keeps its content instead of reading the file again
- **Breaking:** an `id` in a YAML expectations file is no longer ignored, as in JSON: it must be a UUID, it is kept, and an expectation repeating an earlier `id` replaces that one
- `request: "^$"` on an expectation matches an empty body, or a GET without query parameters (it matched nothing before)
- A GET expectation whose `request` is not a valid query, such as `^a=[0-9]+;?$`, is matched as a regex (it matched only identical text before)
- Record/proxy mode saves JSON request bodies as exact text in `request` instead of `request_json`

### Fixed
- A GET with a malformed query such as `?q=100%` is matched on its raw query; the malformed part used to be dropped before matching
- A proxy recording no longer answers other requests: path, query and body match exactly
- Gzip responses are recorded decoded, so they survive an export and reload; exchanges that cannot be recorded faithfully (non-GET with a query, GET with a body, request bodies over 1 MiB or not text, responses with a non-text body or header, or another encoding) are forwarded and not saved, with the reason in the log
- An upstream response starting with `@` could make record/proxy mode read a local file and serve its content; such a response is no longer saved
- Concurrent requests can no longer exceed the `times` cap of an expectation

## [2.0.0-rc.1] - 2026-12-24

### Added
- `GET /healthz` returns `200` while the server is serving
- Record/proxy mode: with `PROXY_TARGET` set, unmatched requests are forwarded to that upstream and the response is saved as a new expectation; off by default
- Fault injection on an expectation: `error_rate` with an optional `seed`, `retry_after` on `503` responses, and `stream_chunks` to write the body in flushed chunks
- CORS headers on `/api/*` responses, including preflights; `CORS_ALLOW_ORIGIN` sets the allowed origin (default `*`)
- `GET /api/history?wait=<duration>` blocks until a request arrives, or confirms that none did with the `X-Mock-Server: timed-out` header; client method `WaitForHistory(ctx, filter, timeout)`
- `POST /api/expectation` accepts a caller-supplied `id` (UUID); an existing ID is replaced in place and answers `200`
- `GET /openapi.yaml` serves the OpenAPI 3.0 spec, embedded at build time from `internal/services/server/openapi.yaml`, so a client pointed only at a running URL can discover the API
- Optional `delay_ms` (0–60000) on an expectation delays the response to simulate slow upstreams; out-of-range values are rejected with `400`
- `GET /api/history` returns received requests as JSON (with the matched `expectation_id`)
- `DELETE /api/history` and `DELETE /api/expectations` reset state between tests
- `PUT /api/expectations` atomically replaces the whole expectation set with the JSON array in the body (the dashboard export format), returning the new IDs in input order
- Client methods `GetHistory`, `ClearHistory`, `ClearExpectations`, `ReplaceExpectations`
- Optional display-only `name` on an expectation, shown in `GET /api/expectations`, matched history entries (`expectation_name`), the dashboard, exports and the 404 near-miss list
- Optional `times` on an expectation caps how many requests it matches; once exhausted the lookup skips it and falls through to the next match, exhausted expectations stay listed in `GET /api/expectations` with their `matched_count`, and values below 1 are rejected with `400`
- `GET /api/expectation/{id}?wait=<duration>&count=<n>` blocks until the expectation matched `n` times in total (default 1) instead of sleep loops; removing, clearing or replacing the expectation ends the wait with `404`, and a deadline or shutdown ends it with `"timed_out": true` plus the `X-Mock-Server: timed-out` header; at most 64 waits block at once (`503` beyond) and pending waits are answered on shutdown
- Client method `WaitForExpectation(ctx, id, timeout, count)`; `MatchStatus` gains `TimedOut`
- Optional `request_json` on an expectation matches the request body as a JSON subset: every key of the expectation must be present with a matching value (objects recursively, arrays with the same length and order, numbers by value); a body that is not valid JSON never matches, and setting both `request_json` and `request` is rejected with `400`
- Optional `request_headers` on an expectation matches request headers: every entry must match; a bare string is an exact value match, `*` requires the header to be present, a `re:` prefix marks a regex against the value and an empty string means the header is not required; names compare case-insensitively, a header missing from the request fails the match unless not required, any value of a repeated header satisfies the rule, and bad regexes are rejected with `400`; honored in startup config files (YAML and JSON) and the Go client payload
- `GET /api/history?limit=N&since=<RFC3339>` filters the history: `limit` returns the newest N entries (oldest first), `since` only entries recorded strictly after that instant, and every entry now carries a monotonic `id` that keeps counting across `DELETE /api/history`; client method `GetHistoryFiltered(ctx, HistoryFilter{Limit, Since})`
- `PATCH /api/expectation/{id}` merges only the fields supplied in the body into an existing expectation; fields the body omits keep their stored values, the merged result is validated like a PUT body, and `PUT` stays a full replace
- Client method `PatchExpectation(ctx, id, patch)` sends the merge via `ExpectationPatch`; `nil` fields are left out of the request

### Changed
- **Breaking:** the Go module path is now `github.com/andboson/mock-server/v2`; import the client from `github.com/andboson/mock-server/v2/pkg/client`
- **Breaking:** `/healthz` and `/openapi.yaml` are served by the server and can no longer be mocked, and unmatched requests under `/api/` are no longer recorded in the history
- **Breaking:** when several expectations match, the newest one wins (it was the first); config-loaded expectations count in load order, and the 404 near-miss list is now newest first
- **Breaking:** an unmatched request now gets a plain-text `404` body (it was empty) and an `X-Mock-Server: unmatched` header, listing up to 5 near-miss expectations (method and path match, body or headers do not) by `id`
- `/api/history` and `DELETE /api/expectations` are now reserved API routes and can no longer be mocked
- **Breaking:** `POST /api/expectation` and `PUT /api/expectation/{id}` reject unknown JSON fields; clients sending extra fields now get `400` naming the field
- `GET /api/history` now returns `400` for unknown query parameters, a non-positive or non-integer `limit` and a malformed `since` (they were silently ignored)

### Fixed
- On `SIGINT`/`SIGTERM` the server now waits up to 10 s for in-flight requests (including delayed ones) before exiting, instead of dropping them
- Invalid path or request regexes and unloadable file mock responses now return `400` with the error text instead of `500`

## [1.4.0] - 2026-11-22

### Added
- `HISTORY_LIMIT` caps how many requests the history keeps, oldest dropped first (default `1000`, `0` means unlimited); the history used to grow without a limit
- `SIGINT`/`SIGTERM` shut the HTTP server down instead of killing the process (in-flight requests are waited for only since 2.0.0-rc.1)

### Changed
- **Breaking:** the Go module path is now `github.com/andboson/mock-server` (it was `andboson/mock-server`, which `go get` cannot fetch); import the client from `github.com/andboson/mock-server/pkg/client`
- Mock request bodies over 10 MiB are rejected with `413`
- Connections time out after 10 s without complete request headers and after 120 s idle
- Requires Go 1.27.3 (it was 1.25.5); the Docker image is based on distroless instead of minideb

### Fixed
- The REST API rejects `@file` mock responses, which let a caller read any file the server could; re-saving an unchanged file-backed expectation still works
- Request and mock data are escaped in the history dashboard, so a recorded request can no longer inject HTML into it
- Concurrent requests no longer race on `matched_count`

## [1.3.0] - 2026-02-07

No changes to the server or the client.

### Changed
- Release workflow: runs only for published releases, not on every push to `main`; Docker images are tagged with the release version and pushed only after the release binaries are built

## [1.2.1] - 2026-02-07

### Fixed
- Fixed update expectation
### Added
- Update client package to support update expectation

## [1.2.0] - 2026-02-07

### Added
- Expectations CRUD UI
- Client package for interacting with the mock server

### Fixed
- Fixed and extended working with GET requests with accept headers support
- Updated readme

### Changed
- Minor typo fixes

## [1.1.0] - 2026-01-21

### Added
- API endpoints for managing expectations

## [1.0.1] - 2026-01-20

### Added
- Docker compose configuration for easy deployment

## [1.0.0] - 2026-01-20

### Added
- Initial project setup
- Support for external files in mock responses
- Releaser automation configuration
