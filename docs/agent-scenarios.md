# Scenarios for AI agents

Concrete situations where an agent would use the mock server, each with commands to copy. The general loop (discover, arrange, act, assert, reset, persist) and the easily confused field names are in the README under [Using with AI agents](../README.md#using-with-ai-agents); all fields are under [Expectation Format](../README.md#expectation-format).

1. [Test an integration without the real API](#1-test-an-integration-without-the-real-api)
2. [Check retries: fail twice, then succeed](#2-check-retries-fail-twice-then-succeed)
3. [Check timeouts and slow upstreams](#3-check-timeouts-and-slow-upstreams)
4. [Wait for a webhook, or prove a call never happens](#4-wait-for-a-webhook-or-prove-a-call-never-happens)
5. [Record a real API once, then work offline](#5-record-a-real-api-once-then-work-offline)
6. [Fake a streaming response, such as an LLM API](#6-fake-a-streaming-response-such-as-an-llm-api)
7. [Run several agents in parallel](#7-run-several-agents-in-parallel)

## Before you start

You need `bash`, `curl` 7.71 or newer, `jq` and Docker, and mock server 2.0.0 or newer. Start a server for scenarios 1-4 and 6:

```bash
docker run -d --rm --name mock -p 127.0.0.1:8081:8081 andboson/mock-server:2.0.0
curl -sf --retry 10 --retry-delay 1 --retry-all-errors http://localhost:8081/healthz && echo ready
```

- Each scenario expects a server with no expectations and no history. Between scenarios, use the README loop's **Reset** step, or `docker stop mock` and start again.
- Lines marked `# app` stand in for the code you are testing. Replace them with your test suite or app, with its upstream base URL set to the mock server.
- `jq -e` exits with a non-zero code when a check fails.

### What the history leaves out

Checks that read `/api/history` can't notice these requests:

- Unmatched requests to paths under `/api/`. The app gets a `404`.
- Requests the server handles itself: its own API (`/api/expectation`, `/api/expectations`, `/api/history`), `OPTIONS` under `/api/`, `/healthz`, `GET /`, `GET /openapi.yaml` and `GET /expectations-ui`. A path with `//` or `..` is first redirected to its clean form.
- Requests with a body over 10 MiB. The app gets a `413`.
- All but the newest 1000 requests. Start the server with `-e HISTORY_LIMIT=0` to keep all.

If the app may call paths under `/api/`, add this before any other expectation, and again after each reset. It answers the requests from the first bullet, so the history shows them as matched, under its name:

```bash
curl -sf -X POST http://localhost:8081/api/expectation -d '{
  "name": "unexpected-api-call", "path": "^/api/", "status": 404}'
```

## 1. Test an integration without the real API

**When:** the code calls an API you have no credentials for, or one that costs money or changes real data.

```bash
MOCK=http://localhost:8081

curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "charge-created", "method": "POST", "path": "^/v1/charges$",
  "request_json": {"amount": 100, "currency": "usd"},
  "status": 201, "headers": {"Content-Type": "application/json"},
  "mock": "{\"id\": \"ch_1\"}"}'
curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "charge-declined", "method": "POST", "path": "^/v1/charges$",
  "request_json": {"amount": 666},
  "status": 402, "headers": {"Content-Type": "application/json"},
  "mock": "{\"error\": \"card_declined\"}"}'

curl -s -X POST $MOCK/v1/charges -d '{"amount": 100, "currency": "usd"}'  # app
curl -s -X POST $MOCK/v1/charges -d '{"amount": 666, "currency": "usd"}'  # app

curl -sf $MOCK/api/history | jq -e 'map(.expectation_name) == ["charge-created", "charge-declined"]'
```

**It worked when** the app handles both answers correctly and the last command prints `true`: the history holds two calls, one for each expectation, in this order. The check doesn't notice extra body fields, a query string or headers; if those matter, compare `body`, `query` and `headers` in the history.

If it prints `false`, compare the history with the calls you expected. For an entry with `"matched": false` the app got a `404`, whose body names up to five expectations that match the method and path but not the body or headers. A call that is missing may be one the history [leaves out](#what-the-history-leaves-out).

**Browser apps:** the server adds CORS headers only under `/api/`. If the page has another origin, call the mock through your dev server's proxy.

## 2. Check retries: fail twice, then succeed

**When:** you wrote or changed retry or backoff code.

The newest matching expectation answers first, so add the success before the failure. After two answers the failure is used up and the success takes over.

```bash
MOCK=http://localhost:8081

OK=$(curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "ok", "method": "GET", "path": "^/v1/orders$",
  "status": 200, "mock": "[]"}' | jq -r .id)
FAIL=$(curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "unavailable", "method": "GET", "path": "^/v1/orders$",
  "times": 2, "status": 503, "retry_after": 1, "mock": "try later"}' | jq -r .id)

curl -s --retry 3 $MOCK/v1/orders  # app

curl -sf $MOCK/api/expectation/$FAIL | jq -e '.matched_count == 2'
curl -sf $MOCK/api/expectation/$OK | jq -e '.matched_count == 1'
curl -sf $MOCK/api/history | jq -r '.[] | "\(.date) \(.expectation_name)"'
```

**It worked when** the app ends with the success and both checks print `true`. The last command shows when each attempt arrived: at least a second apart if the client respects `Retry-After`. `retry_after` needs status `503`.

- **Client that gives up:** leave out `times`, so every call fails, and check that `matched_count` equals the client's maximum number of attempts.
- **Random failures:** use `error_rate` instead of `times`. `{"status": 500, "error_rate": 30}` answers about 30% of requests with `500` and the rest with `200`, all with the same `mock` body. Add `seed` to repeat the same sequence on a restarted server. It can't promise "exactly two failures"; `times` can.

## 3. Check timeouts and slow upstreams

**When:** the code sets a client timeout, or should stay usable while an upstream is slow.

```bash
MOCK=http://localhost:8081

curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "slow-report", "method": "GET", "path": "^/v1/report$",
  "delay_ms": 3000, "status": 200, "mock": "done"}'

curl -s --max-time 1 $MOCK/v1/report; echo "exit code $?"  # app with a 1s timeout
curl -s --max-time 10 $MOCK/v1/report                      # app with a 10s timeout

curl -sf $MOCK/api/history | jq -e 'length == 2'
```

**It worked when** the first call fails with a timeout after about 1 second (curl: `exit code 28`), the second prints `done` after 3 seconds, and the check prints `true`: one request per call, so nothing was retried behind your back.

Check the timeout in the client. The server counts the request as matched before the delay starts, so `matched_count` and the history look the same whether the client waited or gave up. The delay (at most 60000 ms) comes before the whole response; a response that stalls halfway can't be simulated.

## 4. Wait for a webhook, or prove a call never happens

**When:** a job, queue or webhook calls out after the action that triggered it has returned.

Create an expectation for the call before you trigger it, then block on its ID instead of sleeping:

```bash
MOCK=http://localhost:8081

HOOK=$(curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "order-paid-hook", "method": "POST", "path": "^/hooks/order-paid$",
  "status": 204}' | jq -r .id)

(sleep 2; curl -s -X POST $MOCK/hooks/order-paid -d '{"order": 7}') &  # app

curl -sf "$MOCK/api/expectation/$HOOK?wait=10s" | jq -e '.timed_out != true'
curl -sf $MOCK/api/history | jq -r '.[] | select(.expectation_name == "order-paid-hook") | .body'
```

**It worked when** the wait returns as soon as the call arrives and prints `true`. The last command shows the payload. For several calls add `&count=3`.

To prove that a call does not happen, wait for it and expect the timeout:

```bash
MOCK=http://localhost:8081

REFUND=$(curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "refund", "method": "POST", "path": "^/v1/refunds$",
  "status": 201}' | jq -r .id)
curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "charge", "method": "POST", "path": "^/v1/charges$",
  "status": 201, "mock": "{\"id\": \"ch_1\"}"}'

curl -s -X POST $MOCK/v1/charges -d '{"amount": 100}'  # app: must not refund

curl -sf "$MOCK/api/expectation/$REFUND?wait=5s" | jq -e '.timed_out == true and .matched_count == 0'
```

**It worked when** the check prints `true` after 5 seconds. This proves only that no `POST /v1/refunds` arrived between creating the expectation and the end of the wait, so check that the path is the one the app would call, and make the window longer than the job's usual delay (at most `60s`).

If you don't know which path will be called, use `GET /api/history?since=...&wait=10s`. The first request to reach the history that arrived after `since` ends that wait, whether or not it is the one you care about, and a request the history [leaves out](#what-the-history-leaves-out) doesn't end it. See [Waiting for asynchronous calls](../README.md#waiting-for-asynchronous-calls).

## 5. Record a real API once, then work offline

**When:** you may call the real API now, but want tests that run without it later.

> **Warning: real traffic.** Requests without a matching expectation go to the real API, including `POST` and `DELETE`, with the credentials the app sends. Use a sandbox or test account that you are allowed to call.

> **Warning: stored secrets.** Only the response headers `Authorization`, `Cookie`, `Set-Cookie`, `Proxy-Authorization` and `X-Api-Key` are redacted in recordings. Request paths, `GET` queries, request bodies, response bodies and other response headers, such as `Location` or `X-Auth-Token`, are saved unredacted, so a login request or a returned token ends up in the export. The history also shows request headers, such as `Authorization`, unredacted. At startup the server also logs the path and `request` pattern of every expectation it loads, so a replay server writes recorded request bodies and `GET` queries to its log. Read the export before you replay or commit it. A secret in `path` or `request` is part of what must match, and both are regular expressions: to replace one, use a fake value of only letters and digits, and send the same value from the app.

Start a separate server that records, and send the app's requests through it:

```bash
UPSTREAM=https://api.example.com
REC=http://localhost:8082

docker run -d --rm --name mock-record -p 127.0.0.1:8082:8081 \
  -e HISTORY_LIMIT=0 -e PROXY_TARGET=$UPSTREAM andboson/mock-server:2.0.0
curl -sf --retry 10 --retry-delay 1 --retry-all-errors $REC/healthz

# makes calls to /api/ paths, which are never forwarded, visible in both histories
curl -sf -X POST $REC/api/expectation -d '{
  "name": "unexpected-api-call", "path": "^/api/", "status": 404}'

curl -s "$REC/v1/plans?limit=2"  # app

curl -sf $REC/api/history \
  | jq -c '.[] | select(.matched == false or .expectation_name == "unexpected-api-call") | {method, path, query}'
curl -sf $REC/api/expectations | jq -c '.[] | {id, method, path, request, status}'
```

The first list shows requests that were not recorded. For paths under `/api/`, see the limits below. For the others, `docker logs mock-record` says why, unless the request to the upstream failed: then the app got a `502` with the text `proxy upstream error`, so check `PROXY_TARGET`. The second list shows the recordings, after the expectation for `/api/`. Error answers such as `401` or `500` are recorded too: delete the ones you don't want with `DELETE /api/expectation/{id}` and repeat the request. Then export, stop recording and replay without the upstream:

```bash
curl -sf http://localhost:8082/api/expectations > recorded.json
docker stop mock-record

docker run -d --rm --name mock-replay -p 127.0.0.1:8083:8081 \
  -v "$PWD/recorded.json:/data/recorded.json:ro" \
  -e HISTORY_LIMIT=0 -e EXPECTATIONS_FILE=/data/recorded.json \
  andboson/mock-server:2.0.0
curl -sf --retry 10 --retry-delay 1 --retry-all-errors http://localhost:8083/healthz

curl -s "http://localhost:8083/v1/plans?limit=2"  # app

curl -sf http://localhost:8083/api/history | jq -e \
  'length > 0 and all(.matched and .expectation_name != "unexpected-api-call")'
docker stop mock-replay
```

**It worked when** the app behaves as it did while recording and the check prints `true`: every request in the history was answered by a recording. The check can't notice requests the history [leaves out](#what-the-history-leaves-out), requests sent straight to the real API, or requests that differ from the recorded one in a way the server ignores. If the container stops at once, check that `recorded.json` is readable for other users, because the server doesn't run as root.

Know the limits:

- **Links to the real API:** URLs in `Location` headers and response bodies are saved unchanged. An app that follows an absolute one leaves the mock server and calls the real API, also in replay. Before the export, send the linked requests through the recording server too. Then replace such URLs in the `headers` and `mock` values of `recorded.json` with the replay server's URL. To find links you missed, block the app's access to the real API while it replays, so that following one fails.
- **Redacted headers:** they are replayed as the text `[REDACTED]`. If the app needs one, such as a session cookie in `Set-Cookie`, put a fake value in `recorded.json`.
- **What must match:** the method, the path and the body, or for `GET` the query, with its parameter names in any order and the values of a repeated parameter in the same order (a malformed query only as sent). The query of a non-`GET` request and the body of a `GET` are ignored: a recorded `POST /v1/orders` also answers `POST /v1/orders?dry_run=1` with the same body, in replay and while recording. Look in the history for a non-`GET` entry with a `query` or a `GET` entry with a `body`. Such requests are never recorded themselves.
- Request headers are ignored too, so two users with different tokens get the same answer.
- The first answer is repeated forever. Polling until a status changes needs hand-written expectations with `times`.
- Paths under `/api/` and the requests the server [handles itself](#what-the-history-leaves-out) are never forwarded or recorded. If the real API uses `/api/`, put `/api` in `PROXY_TARGET` and leave it out of the app's base URL. Links in the answers still contain it, so edit those as well.
- A path with an encoded slash (`%2F`) is forwarded but not recorded, so replay has no answer for it unless another expectation matches. Matching compares decoded paths: a recorded `/a/b` also answers `/a%2Fb`, and a recorded `/a%40b` also answers `/a@b`.
- `206` and `304` answers are forwarded but not recorded. Request headers are not matched, so other answers that depend on them, such as `412` or `416`, are recorded and replayed to plain requests too. Delete those, and any `206` or `304` recordings made by earlier versions, then send the request again without headers such as `Range` or `If-None-Match`.

More in [Record/Proxy mode](../README.md#recordproxy-mode).

## 6. Fake a streaming response, such as an LLM API

**When:** the code reads server-sent events, and you want a fixed answer with no tokens spent.

```bash
MOCK=http://localhost:8081

curl -sf -X POST $MOCK/api/expectation -d '{
  "name": "chat-stream", "method": "POST", "path": "^/v1/chat/completions$",
  "request_json": {"stream": true},
  "status": 200, "headers": {"Content-Type": "text/event-stream"},
  "stream_chunks": 8,
  "mock": "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}\n\ndata: [DONE]\n\n"}'

# app: prints the text it put together from the stream
curl -sN -X POST $MOCK/v1/chat/completions -d '{"model": "any", "stream": true, "messages": []}' \
  | sed -n 's/^data: {/{/p' | jq -j '.choices[0].delta.content'

# the raw response, with the size of each chunk in hex
curl -sN --raw -i -X POST $MOCK/v1/chat/completions -d '{"stream": true}'
```

**It worked when** the app shows the complete text, `Hello world`, and the raw response has `Transfer-Encoding: chunked` with several chunks.

The body is cut into at most `stream_chunks` pieces of equal size (the last may be shorter), without regard for where an event ends. That can expose a parser that wrongly expects whole events per read. There is no pause between chunks, so this doesn't imitate typing speed; `delay_ms` only delays the start. To test errors, add another expectation after this one, with status `429` or `500` and `times`, as in [scenario 2](#2-check-retries-fail-twice-then-succeed).

## 7. Run several agents in parallel

**When:** several agents or test shards work at the same time. Expectations and history are global to a server, so one agent's reset would delete another's setup.

Each agent starts its own server and lets Docker choose a free port:

```bash
A=$(docker run -d --rm -p 127.0.0.1::8081 andboson/mock-server:2.0.0)
B=$(docker run -d --rm -p 127.0.0.1::8081 andboson/mock-server:2.0.0)
MOCK_A=http://$(docker port $A 8081)
MOCK_B=http://$(docker port $B 8081)
curl -sf --retry 10 --retry-delay 1 --retry-all-errors $MOCK_A/healthz $MOCK_B/healthz

curl -sf -X POST $MOCK_A/api/expectation -d '{"path": "^/v1/me$", "mock": "agent A"}'
curl -sf -X POST $MOCK_B/api/expectation -d '{"path": "^/v1/me$", "mock": "agent B"}'

curl -sf -X DELETE $MOCK_B/api/expectations  # agent B resets

curl -s $MOCK_A/v1/me
curl -sf $MOCK_B/api/expectations | jq -e 'length == 0'

docker stop $A $B
```

**It worked when** agent A still gets `agent A` after agent B's reset, and the check for B prints `true`. In real use an agent runs only its own half, passes its URL to the app and stops only its own container. More in [Parallel Isolation](../README.md#parallel-isolation).
