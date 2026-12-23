# ADR 0002: API-first SPA with session auth and CSRF protection

Status: accepted (2026-12-23)

## Context

The UI should be a clean React/TypeScript application consuming a documented
API. Authentication needs to be safe for a self-hosted web app without
requiring an external identity provider.

## Decision

- Expose a versioned REST API under `/api/v1`, documented in OpenAPI 3.1.
- Frontend is a React SPA embedded into the Go binary via `go:embed`.
- Sessions use an opaque random token stored hashed in the database and sent in
  an `HttpOnly`, `SameSite=Lax` cookie.
- Mutating requests require an `X-CSRF-Token` header matching the token bound
  to the session. Login and register are exempt because they create a session.
- Passwords are hashed with bcrypt. Errors are structured JSON with stable
  codes and optional field errors; user-facing strings live in the frontend
  locale catalogs.

## Consequences

- No tokens in localStorage and no CORS complexity for the built-in SPA.
- External integrations will later use personal access tokens or OAuth2 rather
  than the browser cookie.
- The OpenAPI contract and frontend generated types must be kept in sync.
