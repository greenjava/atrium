# Example Atrium plugins

Two example WebAssembly plugins are provided. Each directory contains:

- `plugin.json` — the plugin manifest;
- `plugin.wasm` — the compiled WASI module run by Atrium's sandbox;
- `src/` — the Go source code used to build `plugin.wasm`.

| Plugin | Demonstrates |
|---|---|
| `study-tips` | Authenticated HTTP action with no capabilities and a `default_locale` setting (`GET /api/v1/plugins/study-tips/actions/tip?lang=fr`) |
| `course-journal` | Event subscriptions (`events`) and sandboxed per-plugin storage (`storage`) at `/data`, read back through the `summary` action |

## Install the examples locally

```bash
mkdir -p plugins
cp -r examples/plugins/study-tips examples/plugins/course-journal plugins/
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
```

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

## Rebuild the examples

The examples use only the Go standard library and target WASI preview 1:

```bash
make examples-build
```

Each build runs `GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o plugin.wasm .`
inside the plugin's `src` directory.
