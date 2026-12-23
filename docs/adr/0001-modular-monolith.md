# ADR 0001: Modular monolith in Go

Status: accepted (2026-12-23)

## Context

Atrium is a new lightweight LMS for small organizations. It must be easy to
self-host, cheap to maintain, testable, and extensible with plugins. Moodle's
PHP monolith is large and tightly coupled; a distributed microservice
architecture would add operational cost for small deployments.

## Decision

- Use **Go** with the standard library (`net/http`, `database/sql`) instead of
  Laravel Go / Laravel Rust, which were brand-new betas when the project
  started.
- Build a **modular monolith** with one binary and explicit module manifests.
- Enforce boundaries with architecture tests and consumer-defined interfaces.
- Use PostgreSQL or SQLite behind the same SQL dialect helper; SQLite is the
  default for single-binary self-hosting.

## Consequences

- Simple deployment and low memory footprint.
- Module boundaries must be maintained through review and tests; the compiler
  alone does not enforce them across packages.
- Introducing a plugin runtime later will require a stable external contract
  (HTTP webhooks or WASM) rather than Go's fragile native plugin system.
