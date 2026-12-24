# Example Atrium plugins

Two example WebAssembly plugins are provided. Each directory contains:

- `plugin.json` — the plugin manifest;
- `plugin.wasm` — the compiled WASI module run by Atrium's sandbox;
- `src/` — the Go source code used to build `plugin.wasm`.

| Plugin | Demonstrates |
|---|---|
| `study-tips` | Authenticated HTTP action with no capabilities and a `default_locale` setting (`GET /api/v1/plugins/study-tips/actions/tip?lang=fr`) |
| `course-journal` | Event subscriptions (`events`) and sandboxed per-plugin storage (`storage`) at `/data`, read back through the `summary` action |
| `http-client` | Allowlisted outbound HTTP through the `http` capability and `atrium.http_request` host import (`GET /api/v1/plugins/http-client/actions/fetch?url=https://api.example.com/data`) |
| `widget-demo` | Declarative dashboard, course and admin UI widgets through the `widgets` capability (`GET /api/v1/widgets/dashboard`, `GET /api/v1/courses/{courseId}/widgets`, `GET /api/v1/widgets/admin`) |
| `remote-tips` + `remote-tips-server` | Out-of-process HTTP plugin sidecar with auth token support, events, actions and a dashboard widget (`runtime: "http"`) |

## Install the examples locally

```bash
mkdir -p plugins
cp -r examples/plugins/study-tips examples/plugins/course-journal examples/plugins/http-client examples/plugins/widget-demo examples/plugins/remote-tips plugins/
./bin/atrium plugins list
./bin/atrium serve
```

Plugins are scanned at startup; click **Reload plugins** in the admin page or
call `POST /api/v1/admin/plugins/reload` as an owner after adding or removing a
plugin directory. The example plugins execute isolated from the host: no
network, no filesystem beyond the plugin's own `plugin-data/<id>` directory
mounted as `/data`.

## Call an action

```bash
# after signing in with a browser session cookie and CSRF token:
curl -s -b cookies.txt http://localhost:8080/api/v1/plugins/study-tips/actions/tip?lang=fr
curl -s -b cookies.txt http://localhost:8080/api/v1/plugins/course-journal/actions/summary
curl -s -b cookies.txt "http://localhost:8080/api/v1/plugins/http-client/actions/fetch?url=https://api.example.com/data"
```

The `http-client` example only permits `api.example.com` and `*.example.org`
by default; update its `http_allowlist` in `plugin.json` and reload plugins to
target another host.

## Plugin invocation contract

Atrium executes the WASM module as a WASI program, fresh for each call, with a
timeout and a 64 MiB memory limit:

```text
argv:  plugin.wasm <event|action> <name>
stdin: one JSON object
stdout: JSON (required for actions, ignored for events)
stderr: diagnostics logged by the host (truncated)
```

Event input (`argv: plugin.wasm event course.created`):

```json
{
  "kind": "event",
  "plugin": "course-journal",
  "event": "course.created",
  "payload": {
    "org_id": "org_default",
    "actor_id": "user-id",
    "target_type": "course",
    "target_id": "course-id",
    "data": {}
  },
  "config": {}
}
```

Action input (`argv: plugin.wasm action tip`):

```json
{
  "kind": "action",
  "plugin": "study-tips",
  "action": "tip",
  "locale": "fr",
  "request": {
    "method": "GET",
    "path": "/api/v1/plugins/study-tips/actions/tip",
    "query": {"lang": "fr"}
  },
  "user": {
    "id": "user-id",
    "email": "alice@example.com",
    "display_name": "Alice",
    "org_id": "org_default",
    "role": "owner"
  },
  "config": {"default_locale": "en"}
}
```

The `config` object contains the manifest's read-only `config` defaults merged
with editable settings values saved by an administrator over
`/api/v1/admin/plugins/{id}/settings`. In `study-tips`, the `default_locale`
select setting controls the language when neither `?lang` nor
`Accept-Language` is provided. Manifest `settings` entries support `string`,
`secret`, `boolean`, `number` and `select` types; secret values are stored in
the database and injected into `config`, but are never returned by the API.

For `POST` actions, `request.body` contains the parsed JSON request body. A
plugin action must print a valid JSON value (object or array) to stdout;
empty output is treated as `{}`. A non-zero exit code or invalid JSON produces
a `502 plugin.execution_failed` / `plugin.invalid_output` API error.

## Outbound HTTP (`http` capability)

A plugin that declares `"capabilities": ["http"]` must also declare
`"http_allowlist": ["api.example.com", "*.example.org"]` (lowercase hostnames
or `*.` wildcard subdomains). It can import a host function from the `atrium`
module:

```wat
(import "atrium" "http_request"
  (func $http_request (param i32 i32 i32 i32) (result i32)))
```

In Go (WASI preview 1):

```go
//go:wasmimport atrium http_request
//go:noescape
func httpRequest(reqPtr, reqLen, respPtr, respCap uint32) int32
```

Pass a UTF-8 JSON request buffer and a response buffer in linear memory:

```json
{"method": "GET", "url": "https://api.example.com/data",
 "headers": {"Accept": "application/json"}, "body": "optional"}
```

`method` defaults to `GET` and may be `GET`, `HEAD`, `POST`, `PUT`, `PATCH`
or `DELETE`; `headers` is an optional object of string values; `body` is an
optional UTF-8 string (max 64 KiB). Hop-by-hop headers (`Host`, `Connection`,
`Content-Length`, `Transfer-Encoding`, `Upgrade`, `Trailer`, `TE`, `Keep-Alive`,
proxy headers) are rejected. The URL must be `http(s)`, must not contain
credentials, and its hostname must match `http_allowlist`; resolved addresses
must be public (loopback, private, link-local, CGNAT, multicast, documentation
and reserved ranges are denied). Redirects are returned as-is (not followed)
and proxies are disabled.

On success the host writes a JSON object to the response buffer and returns
the number of bytes written:

```json
{"status": 200, "headers": {"Content-Type": ["application/json"]}, "body": "..."}
```

On failure it returns a negative code: `-1` invalid arguments, `-2` invalid
request, `-3` denied by allowlist/address policy, `-4` upstream request failed,
`-5` response too large (bodies over 256 KiB or encoded response over 1 MiB).
The call shares the plugin invocation timeout (default 3 seconds).

## UI widgets (`widgets` capability)

A plugin with `"capabilities": ["widgets"]` declares one or more widgets in
`plugin.json`:

```json
"widgets": [
  {"id": "study-summary", "slot": "dashboard", "title": "Study summary", "action": "dashboard"}
]
```

`slot` is `dashboard`, `course` or `admin` (owner-only); `action` must be
declared in `actions`.
The action returns a strict JSON document:

```json
{
  "kind": "atrium.widget",
  "version": 1,
  "title": "Study summary",
  "elements": [
    {"type": "heading", "text": "Today"},
    {"type": "text", "text": "Review your notes."},
    {"type": "badge", "label": "3 due", "tone": "warning"},
    {"type": "stat", "label": "Session", "value": "25 min"},
    {"type": "list", "items": ["Recall", "Practice"]},
    {"type": "link", "label": "Home", "href": "/"},
    {"type": "divider"}
  ]
}
```

The host validates output (document metadata, at most 50 elements, text/list
limits, allowed tones, safe links) and renders it with host React components.
For course widgets the action also receives `course_id` and `course_title` in
`request.query`; the host rejects requests when the user cannot access the
course. Invalid or failing widgets are logged and skipped so one plugin cannot
break the page.

## Out-of-process example (`remote-tips`)

`remote-tips` is an HTTP-runtime plugin manifest that points at
`http://127.0.0.1:18099/invoke`; `remote-tips-server/main.go` is its
standalone sidecar. It handles `ping`, returns a localized dashboard widget
from `dashboard`, acknowledges `course.created` events and optionally checks
`Authorization: Bearer <REMOTE_TIPS_TOKEN>` when that environment variable is
set on the sidecar (add `"auth_token_env": "REMOTE_TIPS_TOKEN"` to the
manifest to have Atrium send it).

```bash
cp -r examples/plugins/remote-tips plugins/
go run ./examples/plugins/remote-tips-server
# in another terminal:
curl -s -b cookies.txt http://localhost:8080/api/v1/plugins/remote-tips/actions/ping
```

The sidecar can also be run from a container or separate service; expose an
HTTPS endpoint and configure `auth_token_env` when it is not on a private
network.

## Rebuild the examples

The examples use only the Go standard library and target WASI preview 1:

```bash
make examples-build
```

Each build runs `GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o plugin.wasm .`
inside the plugin's `src` directory.

## Sign and verify a plugin

The example plugins are shipped unsigned. To exercise signed bundles, generate
a development key and sign a copied plugin directory (including its `src/`
files):

```bash
./bin/atrium plugins keygen -key-id dev-key -output /tmp/dev-key.json
./bin/atrium plugins sign -dir plugins/study-tips -key /tmp/dev-key.json
export ATRIUM_PLUGIN_TRUSTED_KEYS='dev-key=<public key printed by keygen>'
./bin/atrium plugins list
```

`plugins list` reports `"signature": {"state":"verified","key_id":"dev-key"}`
for a valid bundle. Set `ATRIUM_PLUGIN_SIGNATURE_POLICY=require` to reject
unsigned or untrusted plugins. Do not commit private signing keys.
