#!/usr/bin/env python3
"""Build and package Atrium release archives for all supported targets."""

from __future__ import annotations

import argparse
import datetime as dt
import gzip
import hashlib
import io
import os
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

    patterns = (
        f"atrium_{version}_*.tar.gz",
        f"atrium_{version}_*.zip",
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
    artifacts = sorted(
        list(out_dir.glob(f"atrium_{version}_*.tar.gz"))
        + list(out_dir.glob(f"atrium_{version}_*.zip"))
    )
    if not artifacts:
        raise ReleaseError(f"no release archives found in {out_dir}")
    checksum_file = out_dir / f"atrium_{version}_checksums.txt"
    lines = [f"{file_sha256(path)}  {path.name}" for path in artifacts]
    checksum_file.write_text("\n".join(lines) + "\n", encoding="utf-8")
    verify_checksums(checksum_file)
    return checksum_file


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
    ldflags = " ".join(
        (
            "-s -w",
            f"-X github.com/jwaechter/atrium/internal/platform/version.Version={version}",
            f"-X github.com/jwaechter/atrium/internal/platform/version.Commit={commit}",
            f"-X github.com/jwaechter/atrium/internal/platform/version.BuildDate={build_date}",
        )
    )
    subprocess.run(
        [
            "go",
            "build",
            "-trimpath",
            "-buildvcs=true",
            "-ldflags",
            ldflags,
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


def package_release(
    version: str,
    commit: str,
    build_date: str,
    out_dir: Path,
    repo_root: Path,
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
            if goos == "windows":
                create_zip(stage, output / f"{name}.zip", name)
            else:
                create_tar_gz(stage, output / f"{name}.tar.gz", name)
    finally:
        shutil.rmtree(tmp_root, ignore_errors=True)

    checksum_file = write_checksums(output, version)
    print(f"Release archives written to {output} ({checksum_file.name})")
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
    args = parser.parse_args(argv)

    try:
        version = validate_version(args.version)
        repo_root = args.repo_root.resolve()
        commit = args.commit or default_commit(repo_root)
        package_release(
            version, commit, args.build_date, Path(args.out_dir), repo_root
        )
    except (ReleaseError, OSError, subprocess.CalledProcessError) as exc:
        print(f"release packaging error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
