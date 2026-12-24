# Contributing to Atrium

## Pull request workflow

1. Branch from `dev` using `feature/<topic>`, `fix/<topic>` or `chore/<topic>`.
2. Implement the change with tests and documentation.
3. Run the local checks:
   ```bash
   make lint
   go test ./...
   cd web && npm run build
   ```
4. Open a pull request targeting `dev` and fill in the PR template
   (`.github/pull_request_template.md`).
5. Keep the PR title in the project style: an emoji followed by a concise
   description, for example `✨ add ...` or `🐛 fix ...`.
6. Resolve CI and review findings before merging. Do not merge while required
   checks are failing.

### Automated pull request checks

- `CI` (`.github/workflows/ci.yml`) runs TypeScript build/lint/typecheck,
  `gofmt`, `go vet`, `golangci-lint`, Go race tests, PostgreSQL integration
  tests, binary smoke tests and security checks (`govulncheck`, `npm audit`).
- `PR checks` (`.github/workflows/pr-checks.yml`) validates the PR title and
  required description sections (`## Summary`, `## Tests`, `## Checklist`)
  using `.github/scripts/check_pr.py`.
- `Release` (`.github/workflows/release.yml`) runs on `v*.*.*` tags, validates
  the changelog and version files, packages Linux/macOS/Windows archives, smoke
  tests the Linux archive and publishes a GitHub Release. See
  [`docs/RELEASING.md`](docs/RELEASING.md) for the release checklist.
- Release metadata tests can run locally with
  `python3 -m unittest discover -s .github/scripts -p 'test_*.py'`; validate a
  release with `make release-check TAG=vX.Y.Z`.
- CodeRabbit reviews pull requests targeting `dev` using `.coderabbit.yaml`
  and posts incremental reviews when the PR is updated.
- AI review (`.github/workflows/ai-review.yml`, powered by
  `greenjava/ai-review-kit`) reviews pull requests targeting `dev` with
  Mistral 5 Flash. Automatic reviews are limited to maintainers and explicitly
  allowed authors, or to pull requests labeled `ai-review` by a maintainer.
  Review rules live in `.github/ai-review.md`.

## CodeRabbit review guidance

`.coderabbit.yaml` sets English review language (`en-US`), a balanced review profile,
ignored generated/binary paths and path-specific instructions for Go modules,
platform packages, React/TypeScript, locales, OpenAPI and GitHub workflows.

- Read and address actionable findings, or reply explaining why a finding does
  not apply. Prefer pushing a fix commit over blindly accepting suggestions.
- Push follow-up commits to the PR branch; CodeRabbit reviews new commits
  incrementally. You can also ask `@coderabbitai review` for another review or
  `@coderabbitai full review` for a complete pass.
- Findings from the Free plan review are advisory; required CI checks and
  human verification remain the merge gate.
- Keep generated artifacts (`web/dist`, `node_modules`, `*.wasm` binaries) out
  of review scope unless the change intentionally updates an example binary.

## Architecture rules

Read [`docs/MODULES.md`](docs/MODULES.md) before adding a module or changing
module boundaries. Feature modules must not import each other or
`internal/app`; cross-module contracts live in `internal/platform` and are
wired in `internal/app`.

## Releases

Follow [`docs/RELEASING.md`](docs/RELEASING.md) and keep
[`CHANGELOG.md`](CHANGELOG.md) up to date for user-visible changes.
