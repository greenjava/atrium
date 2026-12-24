# Releasing Atrium

Atrium uses [Semantic Versioning](https://semver.org/) tags of the form
`vMAJOR.MINOR.PATCH` (prereleases such as `v0.2.0-rc.1` are also supported).
The Git tag is the release trigger: pushing a tag runs the
[`Release`](../.github/workflows/release.yml) workflow, which validates release
metadata, builds and packages cross-platform binaries, smoke-tests the Linux
archive and publishes a GitHub Release.

## Release artifacts

Each release publishes archives for these targets:

| OS | Architectures | Archive |
| --- | --- | --- |
| Linux | `amd64`, `arm64` | `atrium_<version>_linux_<arch>.tar.gz` |
| macOS | `amd64`, `arm64` | `atrium_<version>_darwin_<arch>.tar.gz` |
| Windows | `amd64`, `arm64` | `atrium_<version>_windows_<arch>.zip` |

Every archive contains the `atrium` binary (`atrium.exe` on Windows),
`README.md`, `CHANGELOG.md` and `LICENSE` in a versioned top-level directory. A
`atrium_<version>_checksums.txt` file with SHA-256 checksums is published
alongside the archives. Binaries embed the release version, full commit SHA
and commit timestamp; `atrium version` prints them.

## Preparing a release

1. Make sure `dev` is green in CI and contains every change intended for the
   release.
2. Update `CHANGELOG.md`: move entries from `## [Unreleased]` into a new
   `## [X.Y.Z] - YYYY-MM-DD` section and update the comparison links.
3. Bump the source version in `internal/platform/version/version.go` and
   `web/package.json` (and `web/package-lock.json`) to `X.Y.Z`.
4. Validate the metadata and, if desired, build the archives locally:

   ```bash
   make release-check TAG=vX.Y.Z
   make release-build TAG=vX.Y.Z
   ```

   `make release-check` validates the tag format, the changelog section and
   that both version files match the tag. `make release-build` requires the
   frontend build and Python 3, compiles all targets into `dist/` and verifies
   checksums.
5. Open a release preparation pull request targeting `dev`, merge it once CI
   and review are green.
6. Create an annotated tag on the `dev` commit and push it:

   ```bash
   git checkout dev
   git pull --ff-only
   git tag -a vX.Y.Z -m "Atrium vX.Y.Z"
   git push origin vX.Y.Z
   ```

   Pushing the tag starts the `Release` workflow.
7. Fast-forward `main` to the same `dev` commit:

   ```bash
   git checkout main
   git pull --ff-only
   git merge --ff-only dev
   git push origin main
   ```

8. Watch the `Release` workflow finish. It has three jobs: `verify`
   (tag/changelog/version validation and release notes extraction), `build`
   (frontend build, cross-compilation, packaging, checksums and a Linux binary
   smoke test) and `publish` (checksum re-verification, draft release upload
   and a second tag-to-commit check before publishing). Only `publish` has
   `contents: write`; the workflow needs no custom secrets beyond the
   repository `GITHUB_TOKEN`. Prefer protecting release tags with a repository
   ruleset so only maintainers can move or delete them.

## Verifying a published release

Download the archive for your platform and the checksums file from the GitHub
Release page, then verify and run it:

```bash
sha256sum -c atrium_X.Y.Z_checksums.txt --ignore-missing
tar -xzf atrium_X.Y.Z_linux_amd64.tar.gz
./atrium_X.Y.Z_linux_amd64/atrium version
./atrium_X.Y.Z_linux_amd64/atrium serve
```

On Windows, extract the `.zip` archive and run `atrium.exe version` or
`atrium.exe serve`. Prerelease tags create GitHub prereleases automatically.

## Failure and rollback

- If `verify` or `build` fails, no GitHub Release is created. Fix the metadata
  or build issue on `dev`, delete the local/remote tag, and tag the corrected
  commit again. Do not move a tag that has already been published.
- If `publish` fails after the workflow ran validation and build, inspect the
  failed job, remove any partial release if necessary and re-run the workflow
  from the same tag once the cause is fixed.
- If a release is broken after publication, keep the tag immutable and prepare
  a new patch release (`vX.Y.(Z+1)`) from a fix on `dev`, then fast-forward
  `main` again.
