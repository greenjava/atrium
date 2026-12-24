# AGENTS.md

Instructions for AI coding agents working in this repository. Read this file
before making changes, then follow the linked project documents for details.

## Project

Atrium is a lightweight, self-hosted learning management system written in Go
with an embedded React + TypeScript SPA, SQLite/PostgreSQL support and
WebAssembly or out-of-process HTTP plugins. It is licensed under AGPL-3.0.

## Required reading

- [`CONTRIBUTING.md`](CONTRIBUTING.md): branch, pull request, local checks and
  CodeRabbit workflow.
- [`docs/MODULES.md`](docs/MODULES.md): module boundaries and architecture
  rules.
- [`docs/RELEASING.md`](docs/RELEASING.md): versioning, packaging, tagging and
  release verification.
- [`api/openapi.yaml`](api/openapi.yaml): HTTP API contract.
- [`.github/pull_request_template.md`](.github/pull_request_template.md):
  required PR description sections.

## Non-negotiable conventions

- Branch from `dev` using `feature/<topic>`, `fix/<topic>` or `chore/<topic>`
  and open pull requests against `dev`; do not push directly to `dev`/`main`.
- Feature modules must never import another feature module or `internal/app`.
  Cross-module reads use small interfaces declared by the consuming module and
  wired in `internal/app`; shared contracts live in `internal/platform`.
- Keep modules thin at the boundary: add focused files where practical, avoid
  duplicating logic and preserve existing naming and package patterns.
- Never commit secrets, credentials, private keys, `web/dist`, `node_modules`,
  `bin/`, `dist/` or other generated artifacts.
- PR titles use the emoji + concise description style (for example
  `✨ add ...` or `🐛 fix ...`). PR bodies must contain `## Summary`, `## Tests`
  and `## Checklist` sections.
- Merge pull requests with squash merges: use the emoji PR title as the commit
  subject and concise bullet lines as the commit body, matching repository
  history.
- User-visible changes require updated docs (`README.md`, `CHANGELOG.md`,
  OpenAPI) and EN/FR locale catalog parity.
- Database changes require additive migrations, migration tests, and a review of
  backup/restore impact and SQLite/PostgreSQL portability (`db.Rebind`).
- Mutations require organization/course/group authorization checks, input
  validation and limits, and audit events where the module records them.
- Respect existing security boundaries: plugins run in WASM or out-of-process
  HTTP; WASM plugin outbound HTTP is allowlisted with SSRF protections, while
  out-of-process HTTP sidecar endpoints are trusted configuration. Untrusted
  input is never rendered as raw HTML.

## Checks before pushing

Run the relevant checks from the repository root:

```bash
make lint
go test ./...
# When web/ changed:
(cd web && npm run build)
# When release scripts/templates changed:
python3 -m unittest discover -s .github/scripts -p 'test_*.py'
# When preparing a release:
make release-check TAG=vX.Y.Z
```

Useful commands:

- `make web-build`, `make build`, `make tray-build`, `make examples-build`.
- `make release-build TAG=vX.Y.Z` requires Python 3, nFPM 2.49.2 and prebuilt
  macOS tray binaries (`TRAY_PREBUILT_DIR=...`); CI builds the macOS tray.
- Keep `go.mod`/`go.sum` tidy (`go mod tidy`) and Go files formatted with
  `gofmt`; frontend code is checked with Biome and strict TypeScript.

## Pull requests and CodeRabbit

- Address actionable review findings or reply with a concrete technical
  reason. Push follow-up fixes to the PR branch and re-run relevant checks.
- CodeRabbit is configured in `.coderabbit.yaml` for PRs targeting `dev` with
  path-specific instructions.
- Do not recreate removed CodeRabbit CLI/agent workflows or commit sensitive
  CodeRabbit keys. Required CI checks and human verification are the merge gate;
  release tags are created after merge.
- For GitHub workflow or release script changes, keep least-privilege
  permissions (`contents: write` only in publish, `packages: write` only in
  container), validate checksums, and verify tag-to-commit mapping before
  publishing.

## Release process

Follow [`docs/RELEASING.md`](docs/RELEASING.md). In short:

1. Prepare a release PR on `dev`: move `Unreleased` changelog entries into a
   dated `## [X.Y.Z]` section and bump the version in
   `internal/platform/version/version.go`, `web/package.json` and
   `web/package-lock.json`.
2. Merge when CI and review are green, then create and push an annotated tag
   `vX.Y.Z` on `dev` and fast-forward `main` to the same commit.
3. Never move or recreate a tag once the container image has been pushed. If
   `verify` or `build` fails before anything is published, fix it on `dev` and
   retag the corrected commit. If `container` or `publish` fails, follow the
   job-specific recovery in [`docs/RELEASING.md`](docs/RELEASING.md) and re-run
   from the same tag.
4. Release artifacts include binary archives, Linux `.deb`/`.rpm` packages,
   Windows `.msi` installers and macOS `Atrium.app` (with tray). The archives,
   packages and installers are covered by SHA-256 checksums; the multi-arch
   `ghcr.io/greenjava/atrium` container image is published separately via GHCR.

## Code style and platform specifics

- Go: standard `gofmt`, `go vet`, `golangci-lint`; keep context cancellation,
  resource cleanup and error wrapping explicit.
- Web: React function components, strict TypeScript, Biome formatting/import
  order, accessible markup and translation keys in both `en.json` and `fr.json`.
- Desktop tray: `cmd/atrium-tray` uses `fyne.io/systray` (pure Go on Linux and
  Windows, cgo/Cocoa on macOS). Keep headless server builds independent of the
  tray and preserve graceful shutdown/log-file behavior.
- Release packaging: use portable Python helpers under `.github/scripts/` where
  possible; do not rely on GNU-only shell utilities.
