# Module contract

Each feature lives under `internal/modules/<id>` and exposes:

```go
func Manifest() module.Manifest
func Migrations() []database.Migration
```

The manifest declares the module ID, version, description and dependencies on
other modules. The app registers all manifests in a `module.Registry`, validates
dependencies and cycles, then applies migrations before serving traffic.

## Own your data

- A module owns its tables and never queries another module's tables directly.
- Cross-module reads go through small interfaces declared by the **consumer**
  and wired in `internal/app` (see `courses.OrgMembership` and
  `directory.Users`).
- Cross-module writes are not allowed in v0.1; coordinate through the app or an
  explicit use-case in `internal/app`.

## Definition of done for a module

1. SQL migrations under `migrations/` (versioned, no destructive edits).
2. Domain service with explicit validation and authorization on every method.
3. Errors mapped to stable API error codes in the HTTP layer.
4. Routes registered through the module handler and wrapped with `requireAuth`.
5. Audit events for every state-changing action.
6. Unit tests for validation/authorization, integration tests on a real
   SQLite database, and HTTP tests in `internal/app/app_test.go`.
7. User-facing strings in `web/src/locales/en.json` and `fr.json` (kept in
   parity by `TestLocaleCatalogsStayInSync`).
8. No import of another module (verified by `TestModuleImportBoundaries`).

## Extension points

1. **Plugins** (WASM or out-of-process HTTP sidecar): see
   [`examples/plugins/README.md`](../examples/plugins/README.md) and
   [`docs/adr/0004-wasm-plugins.md`](adr/0004-wasm-plugins.md). Plugins declare
   a manifest, subscribe to domain events, expose authenticated actions and
   declarative UI widgets. WASM plugins run sandboxed via wazero with explicit
   capabilities (`events`, `storage`, `http`, `widgets`), a timeout and bounded
   output; HTTP plugins use a sidecar endpoint with optional bearer-token auth.
2. **Compiled-in modules**: add a new package under `internal/modules/<id>`.

## Module-context extension points

- **New activity/resource type**: add a value to the resource type validation
  and a renderer in the frontend, then later promote it to a module implementing
  a `ResourceType` contract.
- **New role/capability**: extend `internal/platform/authz` and add matrix tests.
- **New module**: create `internal/modules/<id>`, implement the manifest and
  migrations, define consumer interfaces for cross-module needs, wire it in
  `internal/app` and register its routes.
