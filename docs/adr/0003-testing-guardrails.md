# ADR 0003: Test guardrails for AI-assisted development

Status: accepted (2026-12-23)

## Context

Parts of the code will be generated or modified by AI agents. Passing tests
must catch regressions, privilege escalation, cross-module coupling, broken
migrations and missing translations.

## Decision

- Tests are the merge gate: unit, integration on real SQLite, full HTTP flows
  with cookies/CSRF, authorization matrices, migration rollback, architecture
  import checks, and locale parity checks.
- CI runs `go test -race ./...`, `go vet ./...`, frontend type checking and the
  production build.
- Every module has an explicit definition of done (see `docs/MODULES.md`).
- Stable error codes and OpenAPI keep the frontend/backend contract explicit.

## Consequences

- AI-generated code can propose changes, but cannot silently bypass contracts
  unless tests are weakened in the same change.
- Mutation testing and dependency vulnerability scanning should be added as the
  codebase grows; tests cannot prove the absence of security bugs.
- Test files should be reviewed carefully when modified by an agent.
