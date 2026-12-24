# Releasing Atrium

Atrium uses [Semantic Versioning](https://semver.org/) tags of the form
`vMAJOR.MINOR.PATCH` (prereleases such as `v0.2.0-rc.1` are also supported).
The Git tag is the release trigger: pushing a tag runs the
[`Release`](../.github/workflows/release.yml) workflow, which validates release
metadata, builds archives, Linux packages, a Windows installer and a
multi-architecture container image, smoke-tests the Linux artifacts and
publishes a GitHub Release.

## Release artifacts

Each release publishes these artifacts:

| Artifact | Names |
| --- | --- |
| Linux archives | `atrium_<version>_linux_<arch>.tar.gz` |
| macOS archives | `atrium_<version>_darwin_<arch>.tar.gz` (includes `Atrium.app`) |
| Windows archives | `atrium_<version>_windows_<arch>.zip` |
| Linux packages | `atrium_<version>_linux_<arch>.deb`, `atrium_<version>_linux_<arch>.rpm` |
| Windows installer | `atrium_<version>_windows_<arch>_setup.msi` |
| Checksums | `atrium_<version>_checksums.txt` |
| Container image | `ghcr.io/greenjava/atrium:<version>`, `:v<version>`, `:latest` (final releases only) |

Supported binaries and packages: Linux `amd64`/`arm64`, macOS `amd64`/`arm64`
and Windows `amd64`/`arm64`. `atrium-tray` provides the desktop tray application
on all three platforms. Every archive contains the `atrium` binary
(`atrium.exe` on Windows), `atrium-tray` (`atrium-tray.exe` on Windows, or
`Atrium.app` on macOS), `README.md`, `CHANGELOG.md` and `LICENSE` in a
versioned top-level directory. The checksum file covers every archive, package
and installer; the container image is distributed separately via GHCR.

Linux packages also include:

- `/usr/bin/atrium` and `/usr/bin/atrium-tray`
- `/usr/share/applications/atrium.desktop`
- `/usr/share/icons/hicolor/512x512/apps/atrium.png`
- `/usr/share/doc/atrium/{README.md,CHANGELOG.md,LICENSE}`
- `/usr/lib/systemd/system/atrium.service`
- `/etc/atrium/atrium.env` (marked as a configuration file to preserve local
  edits on upgrade)

The `atrium.service` unit runs with a systemd dynamic user, stores persistent
data in `/var/lib/atrium` and reads optional overrides from
`/etc/atrium/atrium.env`.

The Windows MSI installs `atrium.exe` and `atrium-tray.exe` per-user under
`%LOCALAPPDATA%\Programs\Atrium` with Start Menu and Desktop shortcuts to the
tray application; it does not require administrator elevation. The tray stores
its data in `%LOCALAPPDATA%\Atrium`.

The macOS archive contains `Atrium.app` with a menu bar icon and the `atrium`
CLI binary. The tray app requires macOS 12 Monterey or newer and stores its
data in `~/Library/Application Support/Atrium`. The bundle is currently
unsigned; users may need to allow it in Gatekeeper settings until
signing/notarization is added.

The container image runs as non-root user `65534`, uses `/data` as working
directory and volume, and listens on port `8080`. Its database, uploads,
plugins and backups default to that volume.

Binaries embed the release version, full commit SHA and commit timestamp;
`atrium version` prints them.

## Preparing a release

1. Make sure `dev` is green in CI and contains every change intended for the
   release.
2. Update `CHANGELOG.md`: move entries from `## [Unreleased]` into a new
   `## [X.Y.Z] - YYYY-MM-DD` section and update the comparison links.
3. Bump the source version in `internal/platform/version/version.go` and
   `web/package.json` (and `web/package-lock.json`) to `X.Y.Z`.
4. Validate the metadata and, if desired, build the release artifacts locally:

   ```bash
   make release-check TAG=vX.Y.Z
   make release-build TAG=vX.Y.Z
   ```

   `make release-check` validates the tag format, the changelog section and
   that both version files match the tag. `make release-build` requires the
   frontend build, Python 3 and nFPM 2.49.2 in `PATH`, builds all archives,
   `.deb`/`.rpm` packages and `.msi` installers into `dist/`, and verifies
   checksums. On Linux `amd64`, nFPM can be installed with
   `.github/scripts/install_nfpm.sh v2.49.2 /path/to/tools`. The release
   workflow additionally passes `--docker-context docker-context` so the
   `container` job can build the multi-architecture image from the Linux
   binaries produced by the same packaging run. Because the macOS tray binary
   uses cgo/Cocoa, it must be prebuilt on macOS: the workflow builds it in the
   `tray-macos` job and passes `--tray-prebuilt-dir tray-prebuilt`; local
   `make release-build` can use `TRAY_PREBUILT_DIR=/path/to/tray-prebuilt`.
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

8. Watch the `Release` workflow finish. It has five jobs: `verify`
   (tag/changelog/version validation and release notes extraction), `tray-macos`
   (native macOS tray builds for Intel and Apple Silicon), `build` (frontend
   build, cross-compilation, archives, tray binaries, Linux packages, Windows
   installers, checksums, Docker build context and Linux/`.deb` smoke tests),
   `container` (multi-architecture image build and push to GHCR) and `publish`
   (checksum re-verification, draft release upload and a second tag-to-commit
   check before publishing). Only `container` has `packages: write`, only
   `publish` has `contents: write`, and no custom secrets are needed beyond
   the repository `GITHUB_TOKEN`. Prefer protecting release tags with a
   repository ruleset so only maintainers can move or delete them.

## Verifying a published release

Download the artifacts for your platform and the checksums file from the
GitHub Release page, then verify and run them:

```bash
sha256sum -c atrium_X.Y.Z_checksums.txt --ignore-missing
tar -xzf atrium_X.Y.Z_linux_amd64.tar.gz
./atrium_X.Y.Z_linux_amd64/atrium version
./atrium_X.Y.Z_linux_amd64/atrium serve
```

On Debian/Ubuntu and RPM-based distributions:

```bash
sudo apt install ./atrium_X.Y.Z_linux_amd64.deb
# or: sudo dnf install ./atrium_X.Y.Z_linux_amd64.rpm
sudoedit /etc/atrium/atrium.env
sudo systemctl enable --now atrium
```

On Windows, run `atrium_X.Y.Z_windows_amd64_setup.msi` (or the matching
`arm64` installer) for a per-user installation with shortcuts to the tray
application. The `.zip` archive remains available for manual or server
deployments; run `atrium.exe version`, `atrium.exe serve` or `atrium-tray.exe`.

With Docker:

```bash
docker run -d --name atrium -p 8080:8080 \
  -v atrium-data:/data ghcr.io/greenjava/atrium:X.Y.Z
```

For desktop use, launch `atrium-tray` from the Linux application menu, the
Windows shortcut or `Atrium.app` on macOS. Pass `--no-browser` or set
`ATRIUM_TRAY_NO_BROWSER=1` to avoid opening the browser automatically.

Prerelease tags create GitHub prereleases automatically and do not update the
`latest` container tag. The GHCR package is linked to the repository; adjust
its visibility in the package settings after the first publish if needed.

## Failure and rollback

- If `verify` or `build` fails, no GitHub Release is created and no container
  image is pushed. Fix the metadata or build issue on `dev`, delete the
  local/remote tag, and tag the corrected commit again. Do not move a tag that
  has already been published.
- If `container` fails, the image was not published and the release is not
  published. Fix the cause and re-run the workflow from the same tag.
- If `publish` fails after the workflow ran validation and build, inspect the
  failed job, remove any partial release if necessary and re-run the workflow
  from the same tag once the cause is fixed.
- If a release is broken after publication, keep the tag immutable and prepare
  a new patch release (`vX.Y.(Z+1)`) from a fix on `dev`, then fast-forward
  `main` again.
