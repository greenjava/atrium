#!/usr/bin/env python3
"""Build and package Atrium release archives for all supported targets."""

from __future__ import annotations

import argparse
import datetime as dt
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

from release_meta import ReleaseError, parse_tag  # noqa: E402

REPO_ROOT = SCRIPTS_DIR.parents[1]
TARGETS = (
    ("linux", "amd64"),
    ("linux", "arm64"),
    ("darwin", "amd64"),
    ("darwin", "arm64"),
    ("windows", "amd64"),
    ("windows", "arm64"),
)
NFPM_REQUIRED_VERSION = "2.49.2"
PLACEHOLDER_RE = re.compile(r"@[A-Z0-9_]+@")


def artifact_patterns(version: str) -> tuple[str, ...]:
    return (
        f"atrium_{version}_*.tar.gz",
        f"atrium_{version}_*.zip",
        f"atrium_{version}_*.deb",
        f"atrium_{version}_*.rpm",
        f"atrium_{version}_*_setup.msi",
    )


def artifact_paths(out_dir: Path, version: str) -> list[Path]:
    paths: set[Path] = set()
    for pattern in artifact_patterns(version):
        paths.update(
            path
            for path in out_dir.glob(pattern)
            if path.is_file() or path.is_symlink()
        )
    return sorted(paths)


def validate_version(raw: str) -> str:
    tag = raw.strip()
    if not tag.startswith("v"):
        tag = "v" + tag
    version, _ = parse_tag(tag)
    return version


def prepare_out_dir(out_dir: Path, repo_root: Path, version: str) -> Path:
    if not out_dir.is_absolute():
        out_dir = repo_root / out_dir
    out_dir.mkdir(parents=True, exist_ok=True)
    resolved = out_dir.resolve()
    if resolved == Path("/") or resolved == repo_root or resolved in repo_root.parents:
        raise ReleaseError(
            f"refusing to use release output directory {resolved} because it "
            "contains the repository"
        )
    if not resolved.is_dir():
        raise ReleaseError(f"release output path {resolved} is not a directory")

    patterns = artifact_patterns(version) + (
        f"atrium_{version}_checksums.txt",
    )
    for pattern in patterns:
        for artifact in resolved.glob(pattern):
            if artifact.is_file() or artifact.is_symlink():
                artifact.unlink()
    return resolved


def _archive_entries(stage: Path) -> list[tuple[str, bytes, int]]:
    entries: list[tuple[str, bytes, int]] = []
    for path in sorted(stage.rglob("*")):
        if not path.is_file():
            continue
        mode = stat.S_IMODE(path.stat().st_mode)
        normalized_mode = 0o755 if mode & 0o111 else 0o644
        entries.append(
            (
                path.relative_to(stage).as_posix(),
                path.read_bytes(),
                normalized_mode,
            )
        )
    return entries


def create_tar_gz(stage: Path, destination: Path, top_name: str) -> None:
    entries = _archive_entries(stage)
    with destination.open("wb") as raw:
        with gzip.GzipFile(
            filename="", mode="wb", fileobj=raw, compresslevel=9, mtime=0
        ) as compressed:
            with tarfile.open(
                fileobj=compressed, mode="w", format=tarfile.GNU_FORMAT
            ) as archive:
                directory = tarfile.TarInfo(top_name)
                directory.type = tarfile.DIRTYPE
                directory.mode = 0o755
                directory.mtime = 0
                directory.uid = 0
                directory.gid = 0
                directory.uname = ""
                directory.gname = ""
                archive.addfile(directory)
                for relative, data, mode in entries:
                    info = tarfile.TarInfo(f"{top_name}/{relative}")
                    info.size = len(data)
                    info.mode = mode
                    info.mtime = 0
                    info.uid = 0
                    info.gid = 0
                    info.uname = ""
                    info.gname = ""
                    archive.addfile(info, io.BytesIO(data))


def create_zip(stage: Path, destination: Path, top_name: str) -> None:
    with zipfile.ZipFile(destination, "w") as archive:
        for relative, data, mode in _archive_entries(stage):
            info = zipfile.ZipInfo(
                f"{top_name}/{relative}", date_time=(1980, 1, 1, 0, 0, 0)
            )
            info.compress_type = zipfile.ZIP_DEFLATED
            info.create_system = 3
            info.external_attr = (mode & 0xFFFF) << 16
            archive.writestr(info, data, compresslevel=9)


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_checksums(checksum_file: Path) -> None:
    for line in checksum_file.read_text(encoding="utf-8").splitlines():
        if not line:
            continue
        digest, separator, name = line.partition("  ")
        if not separator or not digest or not name:
            raise ReleaseError(f"invalid checksum entry in {checksum_file}: {line!r}")
        artifact = checksum_file.parent / name
        if not artifact.is_file():
            raise ReleaseError(f"checksum references missing artifact: {artifact}")
        actual = file_sha256(artifact)
        if actual != digest:
            raise ReleaseError(
                f"checksum mismatch for {name}: expected {digest}, got {actual}"
            )


def write_checksums(out_dir: Path, version: str) -> Path:
    artifacts = artifact_paths(out_dir, version)
    if not artifacts:
        raise ReleaseError(f"no release artifacts found in {out_dir}")
    checksum_file = out_dir / f"atrium_{version}_checksums.txt"
    lines = [f"{file_sha256(path)}  {path.name}" for path in artifacts]
    checksum_file.write_text("\n".join(lines) + "\n", encoding="utf-8")
    verify_checksums(checksum_file)
    return checksum_file


def render_template(
    template: Path,
    values: dict[str, str],
    *,
    quote_values: bool = True,
) -> str:
    text = template.read_text(encoding="utf-8")
    for key, value in values.items():
        replacement = json.dumps(value) if quote_values else value
        text = text.replace(f"@{key}@", replacement)
    leftover = sorted(set(PLACEHOLDER_RE.findall(text)))
    if leftover:
        raise ReleaseError(
            f"unresolved template placeholders in {template}: {', '.join(leftover)}"
        )
    return text


def require_tool(name: str) -> str:
    path = shutil.which(name)
    if path is None:
        raise ReleaseError(
            f"{name} not found in PATH; install nFPM {NFPM_REQUIRED_VERSION} "
            "to build Linux packages and the Windows installer"
        )
    return path


def build_linux_packages(
    version: str,
    goarch: str,
    stage: Path,
    out_dir: Path,
    repo_root: Path,
) -> None:
    nfpm = require_tool("nfpm")
    template = repo_root / "packaging/linux/nfpm.yaml.tmpl"
    config_text = render_template(
        template,
        {
            "ARCH": goarch,
            "VERSION": version,
            "BINARY": str(stage / "atrium"),
            "TRAY_BINARY": str(stage / "atrium-tray"),
            "DESKTOP_FILE": str(repo_root / "packaging/linux/atrium.desktop"),
            "ICON_FILE": str(repo_root / "web/public/icons/icon-512.png"),
            "README": str(repo_root / "README.md"),
            "CHANGELOG": str(repo_root / "CHANGELOG.md"),
            "LICENSE": str(repo_root / "LICENSE"),
            "SYSTEMD_UNIT": str(repo_root / "packaging/systemd/atrium.service"),
            "SYSTEMD_ENV": str(repo_root / "packaging/systemd/atrium.env"),
        },
    )
    with tempfile.TemporaryDirectory(prefix="atrium-nfpm-") as tmp:
        config = Path(tmp) / "nfpm.yaml"
        config.write_text(config_text, encoding="utf-8")
        for packager, extension in (("deb", "deb"), ("rpm", "rpm")):
            target = out_dir / f"atrium_{version}_linux_{goarch}.{extension}"
            subprocess.run(
                [
                    nfpm,
                    "pkg",
                    "--config",
                    str(config),
                    "--packager",
                    packager,
                    "--target",
                    str(target),
                ],
                cwd=repo_root,
                check=True,
            )


def build_windows_installer(
    version: str,
    goarch: str,
    stage: Path,
    out_dir: Path,
    repo_root: Path,
) -> None:
    nfpm = require_tool("nfpm")
    template = repo_root / "packaging/windows/nfpm.yaml.tmpl"
    config_text = render_template(
        template,
        {
            "ARCH": goarch,
            "VERSION": version,
            "BINARY": str(stage / "atrium.exe"),
            "TRAY_BINARY": str(stage / "atrium-tray.exe"),
            "README": str(repo_root / "README.md"),
            "CHANGELOG": str(repo_root / "CHANGELOG.md"),
            "LICENSE": str(repo_root / "LICENSE"),
        },
    )
    with tempfile.TemporaryDirectory(prefix="atrium-msi-") as tmp:
        config = Path(tmp) / "nfpm.yaml"
        config.write_text(config_text, encoding="utf-8")
        target = out_dir / f"atrium_{version}_windows_{goarch}_setup.msi"
        subprocess.run(
            [
                nfpm,
                "pkg",
                "--config",
                str(config),
                "--packager",
                "msi",
                "--target",
                str(target),
            ],
            cwd=repo_root,
            check=True,
        )


def prepare_docker_context(context: Path, repo_root: Path) -> Path:
    if not context.is_absolute():
        context = repo_root / context
    context.mkdir(parents=True, exist_ok=True)
    resolved = context.resolve()
    if resolved == Path("/") or resolved == repo_root or resolved in repo_root.parents:
        raise ReleaseError(
            f"refusing to use Docker context {resolved} because it contains the repository"
        )
    for child in ("amd64", "arm64", "data"):
        target = resolved / child
        if target.is_dir():
            shutil.rmtree(target)
        elif target.exists() or target.is_symlink():
            target.unlink()
    (resolved / "data").mkdir(parents=True)
    (resolved / "data" / "README.txt").write_text(
        "Atrium container data volume.\n", encoding="utf-8"
    )
    return resolved


def version_link_flags(
    version: str, commit: str, build_date: str, extra: tuple[str, ...] = ()
) -> str:
    flags = [
        "-s",
        "-w",
        *extra,
        f"-X github.com/jwaechter/atrium/internal/platform/version.Version={version}",
        f"-X github.com/jwaechter/atrium/internal/platform/version.Commit={commit}",
        f"-X github.com/jwaechter/atrium/internal/platform/version.BuildDate={build_date}",
    ]
    return " ".join(flags)


def build_target(
    version: str,
    commit: str,
    build_date: str,
    goos: str,
    goarch: str,
    stage: Path,
    repo_root: Path,
) -> None:
    binary = "atrium.exe" if goos == "windows" else "atrium"
    env = os.environ.copy()
    env.update({"CGO_ENABLED": "0", "GOOS": goos, "GOARCH": goarch})
    subprocess.run(
        [
            "go",
            "build",
            "-trimpath",
            "-buildvcs=true",
            "-ldflags",
            version_link_flags(version, commit, build_date),
            "-o",
            str(stage / binary),
            "./cmd/atrium",
        ],
        cwd=repo_root,
        env=env,
        check=True,
    )
    for name in ("README.md", "CHANGELOG.md", "LICENSE"):
        destination = stage / name
        shutil.copy2(repo_root / name, destination)
        destination.chmod(0o644)


def build_macos_app_bundle(
    version: str, tray_binary: Path, stage: Path, repo_root: Path
) -> None:
    app = stage / "Atrium.app"
    contents = app / "Contents"
    macos_dir = contents / "MacOS"
    resources = contents / "Resources"
    macos_dir.mkdir(parents=True)
    resources.mkdir(parents=True)

    destination = macos_dir / "atrium-tray"
    shutil.copy2(tray_binary, destination)
    destination.chmod(0o755)

    build_version = version.split("-", 1)[0].split("+", 1)[0]
    plist = render_template(
        repo_root / "packaging/macos/Info.plist.tmpl",
        {"BUILD_VERSION": build_version},
        quote_values=False,
    )
    (contents / "Info.plist").write_text(plist, encoding="utf-8")
    (contents / "Info.plist").chmod(0o644)
    shutil.copy2(
        repo_root / "packaging/macos/AppIcon.icns",
        resources / "AppIcon.icns",
    )
    (resources / "AppIcon.icns").chmod(0o644)


def build_tray(
    version: str,
    commit: str,
    build_date: str,
    goos: str,
    goarch: str,
    stage: Path,
    repo_root: Path,
    prebuilt_tray_dir: Path | None,
) -> None:
    if goos == "darwin":
        if prebuilt_tray_dir is None:
            raise ReleaseError(
                "macOS tray binaries must be prebuilt on macOS; pass "
                "--tray-prebuilt-dir DIR with darwin_<arch>/atrium-tray files"
            )
        source = prebuilt_tray_dir / f"{goos}_{goarch}" / "atrium-tray"
        if not source.is_file():
            raise ReleaseError(f"missing prebuilt macOS tray binary: {source}")
        build_macos_app_bundle(version, source, stage, repo_root)
        return

    binary = "atrium-tray.exe" if goos == "windows" else "atrium-tray"
    env = os.environ.copy()
    env.update({"CGO_ENABLED": "0", "GOOS": goos, "GOARCH": goarch})
    extra = ("-H=windowsgui",) if goos == "windows" else ()
    destination = stage / binary
    subprocess.run(
        [
            "go",
            "build",
            "-trimpath",
            "-buildvcs=true",
            "-ldflags",
            version_link_flags(version, commit, build_date, extra),
            "-o",
            str(destination),
            "./cmd/atrium-tray",
        ],
        cwd=repo_root,
        env=env,
        check=True,
    )
    destination.chmod(0o755)


def package_release(
    version: str,
    commit: str,
    build_date: str,
    out_dir: Path,
    repo_root: Path,
    docker_context: Path | None = None,
    tray_prebuilt_dir: Path | None = None,
) -> Path:
    repo_root = repo_root.resolve()
    for required in (
        repo_root / "web/dist/index.html",
        repo_root / "README.md",
        repo_root / "CHANGELOG.md",
        repo_root / "LICENSE",
    ):
        if not required.is_file():
            raise ReleaseError(f"missing required release input: {required}")

    output = prepare_out_dir(out_dir, repo_root, version)
    docker_output = None
    if docker_context is not None:
        docker_output = prepare_docker_context(docker_context, repo_root)
    prebuilt_tray = None
    if tray_prebuilt_dir is not None:
        prebuilt_tray = (
            tray_prebuilt_dir
            if tray_prebuilt_dir.is_absolute()
            else repo_root / tray_prebuilt_dir
        )

    tmp_root = Path(tempfile.mkdtemp(prefix="atrium-release-"))
    try:
        for goos, goarch in TARGETS:
            name = f"atrium_{version}_{goos}_{goarch}"
            stage = tmp_root / name
            stage.mkdir()
            print(f"Building {goos}/{goarch} -> {name}", flush=True)
            build_target(
                version, commit, build_date, goos, goarch, stage, repo_root
            )
            build_tray(
                version,
                commit,
                build_date,
                goos,
                goarch,
                stage,
                repo_root,
                prebuilt_tray,
            )
            if goos == "linux":
                create_tar_gz(stage, output / f"{name}.tar.gz", name)
                build_linux_packages(version, goarch, stage, output, repo_root)
                if docker_output is not None:
                    arch_dir = docker_output / goarch
                    arch_dir.mkdir()
                    shutil.copy2(stage / "atrium", arch_dir / "atrium")
                    (arch_dir / "atrium").chmod(0o755)
            elif goos == "windows":
                create_zip(stage, output / f"{name}.zip", name)
                build_windows_installer(version, goarch, stage, output, repo_root)
            else:
                create_tar_gz(stage, output / f"{name}.tar.gz", name)
    finally:
        shutil.rmtree(tmp_root, ignore_errors=True)

    for goos, goarch in TARGETS:
        if goos == "linux":
            expected = [
                output / f"atrium_{version}_linux_{goarch}.tar.gz",
                output / f"atrium_{version}_linux_{goarch}.deb",
                output / f"atrium_{version}_linux_{goarch}.rpm",
            ]
        elif goos == "windows":
            expected = [
                output / f"atrium_{version}_windows_{goarch}.zip",
                output / f"atrium_{version}_windows_{goarch}_setup.msi",
            ]
        else:
            expected = [output / f"atrium_{version}_{goos}_{goarch}.tar.gz"]
        for path in expected:
            if not path.is_file() or path.stat().st_size == 0:
                raise ReleaseError(f"missing release artifact: {path}")

    checksum_file = write_checksums(output, version)
    print(f"Release artifacts written to {output} ({checksum_file.name})")
    return output


def default_commit(repo_root: Path) -> str:
    result = subprocess.run(
        ["git", "rev-parse", "HEAD"],
        cwd=repo_root,
        capture_output=True,
        text=True,
        check=False,
    )
    return result.stdout.strip() if result.returncode == 0 else "unknown"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", help="release version, for example 0.1.0 or v0.1.0")
    parser.add_argument("out_dir", nargs="?", default="dist", help="output directory")
    parser.add_argument(
        "build_date",
        nargs="?",
        default=os.environ.get("BUILD_DATE")
        or dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        help="UTC build timestamp",
    )
    parser.add_argument(
        "--commit",
        default=os.environ.get("COMMIT", ""),
        help="source commit SHA embedded in binaries",
    )
    parser.add_argument(
        "--repo-root",
        type=Path,
        default=REPO_ROOT,
        help="repository root (defaults to this script's repository)",
    )
    parser.add_argument(
        "--docker-context",
        type=Path,
        help="also stage linux binaries for a Docker build in this directory",
    )
    parser.add_argument(
        "--tray-prebuilt-dir",
        type=Path,
        help="directory with prebuilt darwin_<arch>/atrium-tray binaries",
    )
    args = parser.parse_args(argv)

    try:
        version = validate_version(args.version)
        repo_root = args.repo_root.resolve()
        commit = args.commit or default_commit(repo_root)
        package_release(
            version,
            commit,
            args.build_date,
            Path(args.out_dir),
            repo_root,
            docker_context=args.docker_context,
            tray_prebuilt_dir=args.tray_prebuilt_dir,
        )
    except (ReleaseError, OSError, subprocess.CalledProcessError) as exc:
        print(f"release packaging error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
