# CodeRabbit review setup

## What is configured

- [`.coderabbit.yaml`](../.coderabbit.yaml) configures the CodeRabbit GitHub
  App for pull requests targeting `dev` with incremental reviews, French
  review language, generated/binary path filters and project path
  instructions (module boundaries, access checks, SQL portability, React and
  workflow rules).
- [`.github/workflows/coderabbit-push.yml`](../.github/workflows/coderabbit-push.yml)
  runs the CodeRabbit CLI on every direct push to `dev`. It reviews the pushed
  commit range against the previous commit, fails the job on `major` or
  `critical` findings (`--gate major`), uploads the review log as an artifact
  and skips merge commits created by pull requests already reviewed by the app.
- [`.github/workflows/coderabbit-legacy-audit.yml`](../.github/workflows/coderabbit-legacy-audit.yml)
  is a manual `workflow_dispatch` job for auditing existing code that was
  pushed before CodeRabbit was enabled.

Both CLI workflows are guarded: if the repository secret
`CODERABBIT_API_KEY` is absent they log a notice and exit successfully. They
also call `coderabbit api --api-key-file ... me` before reviewing and check
`principal.key_type`: only an `agentic` key runs reviews. A `user` or
`organization` key logs a warning and skips the CLI review, because CodeRabbit
only accepts Agentic keys (with an assigned seat) for headless CLI reviews.
When the key is invalid/expired or an Agentic review fails, the job fails and
the output is uploaded as an artifact.

## Required setup (one-time)

1. Create a CodeRabbit **Agentic API key** in the CodeRabbit dashboard
   (API Keys, US or EU region matching the account) for a user with an
   assigned CodeRabbit seat. CLI reviews consume the seat/plan allowance or
   usage credits according to the CodeRabbit plan. The key must belong to the
   organization where this repository is installed.
   Note: the CodeRabbit UI can show **User key** and **Organisation key**
   choices on accounts without an Agentic key option; those create key types
   `user`/`organization`, which work for API reads but are not accepted for
   headless CLI reviews. Verify a key with:

   ```bash
   printf '%s' 'cr-...' > /tmp/cr.key
   coderabbit api --api-key-file /tmp/cr.key me
   rm -f /tmp/cr.key
   ```

   `principal.key_type` must be `agentic`. On the Free plan without an
   assigned seat, Agentic keys may not be available; use PR reviews through
   the GitHub App or local CLI with browser login instead.
2. Store it as a GitHub Actions secret:

   ```bash
   gh secret set CODERABBIT_API_KEY --repo greenjava/atrium
   ```

3. If the key was created in the **EU** region, configure the repository
   variable so the CLI targets the right API endpoint:

   ```bash
   gh variable set CODERABBIT_REGION --repo greenjava/atrium --body eu
   ```

   Leave it unset for US keys.

4. Optionally inspect/trigger the legacy audit with `gh`:

   ```bash
   gh workflow run "CodeRabbit legacy audit" --repo greenjava/atrium \
     -f path=internal/platform -f gate=major
   gh run watch --repo greenjava/atrium
   ```

## How to handle existing, never-reviewed code

The GitHub App only reviews pull requests and the CLI reviews the current
snapshot or a diff; replaying thousands of historical commits one by one is
neither useful nor economical. Treat the current `dev` HEAD as the review
baseline:

1. **New work** is reviewed automatically from now on:
   - via the CodeRabbit GitHub App when a PR targets `dev`;
   - via the push workflow when a commit is pushed directly to `dev`.
2. **Existing code** is audited in bounded batches with the manual legacy
   workflow. It creates a temporary local branch, compares an empty-tree
   baseline commit with the current snapshot (without pushing anything) and
   runs CodeRabbit restricted to the requested path.
3. Review high-risk code first, fix `critical`/`major` findings, rerun with the
   same path until the gate passes (or findings are explicitly triaged), then
   move to the next path. Do not review the whole repository in one run: split
   paths to keep reviews readable, fast and within CodeRabbit limits.

Recommended audit order and progress tracker (update the status column as
audits complete):

| Scope | Suggested `path` | Priority | Status |
| --- | --- | --- | --- |
| Composition root and HTTP wiring | `internal/app` | P0 | Pending |
| Shared platform contracts and security | `internal/platform` | P0 | Pending |
| Identity and organizations | `internal/modules/identity`, `internal/modules/orgs` | P0 | Pending |
| Courses, assignments, quizzes, gradebook | `internal/modules/courses`, `internal/modules/assignments`, `internal/modules/quizzes`, `internal/modules/gradebook` | P1 | Pending |
| Access control and collaboration | `internal/modules/groups`, `internal/modules/completion`, `internal/modules/forums`, `internal/modules/files` | P1 | Pending |
| SCORM, LTI, search, webhooks and jobs | `internal/modules/scorm`, `internal/modules/lti`, `internal/modules/search`, `internal/modules/webhooks`, `internal/modules/jobs` | P1 | Pending |
| Remaining modules | `internal/modules/announcements`, `internal/modules/audit`, `internal/modules/backup`, `internal/modules/calendar`, `internal/modules/notifications`, `internal/modules/plugins`, `internal/modules/reports` | P2 | Pending |
| Frontend SPA, PWA and locales | `web/src` | P2 | Pending |
| Examples, CLI and CI | `cmd`, `examples`, `.github` | P2 | Pending |

Use `-f gate=critical` for a quick first pass on noisy or large legacy paths,
then rerun with `major`. The workflow artifact contains the complete review
output for triage.

## Recommended long-term workflow: PR-only

To ensure code is reviewed **before** it lands on `dev`, protect `dev` with a
GitHub ruleset:

- require a pull request before merging;
- require the `CodeRabbit` status check;
- block force pushes and deletions.

Open a PR from a feature branch into `dev` (even solo) and merge after
CodeRabbit has reviewed it. `.coderabbit.yaml` already targets `dev` with
incremental reviews. Once PR-only is enforced, the push workflow is redundant
and can be disabled or removed (merge commits are skipped, but squash merges
would trigger a second review).

## Local review before push

The CLI is optional for developers with a CodeRabbit login or Agentic API key:

```bash
coderabbit auth login
coderabbit review --base dev --committed --gate major
```

Local reviews take several minutes and consume the same plan quota as CLI
reviews; CI remains the guaranteed check.

## Limits

- Push reviews run **after** the commit reached `dev`; they cannot prevent the
  push, only fail the workflow and produce an artifact/log. PR review is the
  only pre-merge gate.
- CLI output is written to the GitHub Actions log and uploaded artifact; it is
  not posted as inline pull request comments.
- The legacy snapshot workflow is manual and does not push branches; it
  reviews the current file tree, not historical versions.
- Generated assets (`web/dist`, `web/node_modules`, WASM binaries, PNG icons)
  are excluded from CodeRabbit path filters.
