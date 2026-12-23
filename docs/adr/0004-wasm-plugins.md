# ADR 0004: WebAssembly plugins with wazero

Status: accepted (2026-12-23)

## Context

Atrium must be extensible without allowing third-party code to crash the host,
read arbitrary files or access the network. Plugins should be installable by
self-hosters by dropping a directory, ideally written in any language that
targets WASI. Go's native `plugin` package is tied to toolchain/dependency
versions and runs unsandboxed in the host process.

## Decision

- Use **wazero** (pure Go WebAssembly runtime) with WASI preview 1.
- A plugin is a directory containing `plugin.json` and a `.wasm` file. The
  manifest is strict JSON (unknown fields rejected), declares an API version,
  capabilities, events and actions.
- Invocation model: the WASM module is a WASI command executed per call with
  JSON on stdin and JSON on stdout, arguments `<event|action> <name>`. This is
  language-agnostic and avoids a custom function ABI.
- Capabilities v1:
  - `events`: receive subscribed domain events;
  - `storage`: get a writable per-plugin directory mounted at `/data`
    (`plugin-data/<plugin-id>`), with no other host filesystem access.
- Limits: 32 MiB max binary, 64 MiB memory limit, 3s timeout configurable,
  1 MiB max stdout, 8 KiB max stderr, 512 KiB max input, one invocation at a
  time per plugin (serialized mutex), anonymous modules so other plugins can
  still run concurrently.
- Event dispatch is best-effort and called synchronously after audit recording;
  failures are logged and never fail the originating API request.
- Plugin actions are exposed as authenticated API endpoints under
  `/api/v1/plugins/{id}/actions/{action}`. All declared actions are available
  to any authenticated user in v1; per-plugin permissions are a future step.
- Invalid plugins are reported but do not block startup. Plugins are discovered
  at startup only (no hot reload).

## Consequences

- Languages: Go (`GOOS=wasip1 GOARCH=wasm`), Rust, Zig, TinyGo, etc. can build
  plugins with the standard WASI contract.
- Per-call instantiation costs milliseconds; state must be persisted through
  `/data` or future host functions. Host storage is the plugin's own directory.
- No network, database or event-emission capabilities yet. Adding them requires
  explicit host modules/capabilities and tests.
- Plugin listing/errors are visible to authenticated users; runtime logs keep
  detailed diagnostics.
