#!/usr/bin/env python3
"""Validate release metadata and extract notes from CHANGELOG.md."""

from __future__ import annotations

import argparse
import datetime as dt
import json
import re
import sys
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
SEMVER_IDENTIFIER = r"(?:0|[1-9]\d*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)"
TAG_RE = re.compile(
    r"^v(?P<version>(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)"
    rf"(?:-{SEMVER_IDENTIFIER}(?:\.{SEMVER_IDENTIFIER})*)?)$"
)
GO_VERSION_RE = re.compile(r'(?m)^\s*Version\s*=\s*"([^"]+)"\s*$')
CHANGELOG_HEADING_RE = re.compile(
    r"^##\s+\[(?P<version>[^\]]+)\]\s*(?:-\s*(?P<date>\d{4}-\d{2}-\d{2}))?\s*$"
)
SECTION_END_RE = re.compile(r"^##\s+")
FENCE_RE = re.compile(r"^\s{0,3}(?P<fence>`{3,}|~{3,})(?P<info>.*)$")
LINK_DEFINITION_RE = re.compile(r"^ {0,3}\[[^\]]+\]:\s+\S")


class ReleaseError(Exception):
    """Raised when release metadata is invalid."""


def parse_tag(tag: str) -> tuple[str, bool]:
    match = TAG_RE.match(tag.strip())
    if match is None:
        raise ReleaseError(
            f"tag {tag!r} must be a semantic version tag such as v1.2.3 or "
            "v1.2.3-rc.1"
        )
    version = match.group("version")
    return version, "-" in version


def read_version_files(version_file: Path, package_json: Path) -> tuple[str, str]:
    try:
        version_text = version_file.read_text(encoding="utf-8")
        package_text = package_json.read_text(encoding="utf-8")
    except OSError as exc:
        raise ReleaseError(f"cannot read version file: {exc}") from exc

    go_match = GO_VERSION_RE.search(version_text)
    if go_match is None:
        raise ReleaseError(f"cannot find Version assignment in {version_file}")

    try:
        package_version = json.loads(package_text).get("version")
    except (json.JSONDecodeError, AttributeError) as exc:
        raise ReleaseError(f"invalid package.json at {package_json}: {exc}") from exc
    if not isinstance(package_version, str) or not package_version:
        raise ReleaseError(f"package.json at {package_json} has no version field")
    return go_match.group(1), package_version


def _fence_marker(line: str) -> tuple[str, int] | None:
    match = FENCE_RE.match(line)
    if match is None:
        return None
    marker = match.group("fence")
    if marker[0] == "`" and "`" in match.group("info"):
        return None
    return marker[0], len(marker)


def _section_lines(lines: list[str], start: int) -> list[str]:
    fence: tuple[str, int] | None = None
    end = len(lines)
    for index in range(start + 1, len(lines)):
        line = lines[index]
        candidate = _fence_marker(line)
        if fence is None:
            if candidate is not None:
                fence = candidate
            elif SECTION_END_RE.match(line):
                end = index
                break
        elif candidate is not None:
            match = FENCE_RE.match(line)
            if (
                match is not None
                and candidate[1] >= fence[1]
                and not match.group("info").strip()
            ):
                fence = None
    body_lines = lines[start + 1 : end]

    # Only trailing link reference definitions belong to the changelog file
    # rather than to the release notes. Link definitions in the middle of a
    # section stay in the notes.
    trim_index = len(body_lines)
    index = len(body_lines) - 1
    while index >= 0:
        line = body_lines[index]
        if not line.strip():
            index -= 1
            continue
        if LINK_DEFINITION_RE.match(line):
            trim_index = index
            index -= 1
            continue
        break
    return body_lines[:trim_index]


def extract_changelog_section(changelog: Path, version: str) -> str:
    try:
        lines = changelog.read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        raise ReleaseError(f"cannot read changelog: {exc}") from exc

    start = None
    release_date = None
    for index, line in enumerate(lines):
        match = CHANGELOG_HEADING_RE.match(line)
        if match is None or match.group("version") != version:
            continue
        start = index
        release_date = match.group("date")
        break

    if start is None:
        raise ReleaseError(
            f"{changelog} has no '## [{version}] - YYYY-MM-DD' section"
        )
    if release_date is None:
        raise ReleaseError(
            f"changelog section [{version}] must include a release date (YYYY-MM-DD)"
        )
    try:
        dt.date.fromisoformat(release_date)
    except ValueError as exc:
        raise ReleaseError(
            f"changelog date {release_date!r} for [{version}] is invalid"
        ) from exc

    body = "\n".join(_section_lines(lines, start)).strip()
    if not body:
        raise ReleaseError(f"changelog section [{version}] is empty")
    return body + "\n"


def load_release(
    tag: str,
    changelog: Path,
    version_file: Path,
    package_json: Path,
) -> tuple[str, bool, str]:
    version, prerelease = parse_tag(tag)
    go_version, package_version = read_version_files(version_file, package_json)
    if go_version != version:
        raise ReleaseError(
            f"{version_file} version {go_version!r} does not match tag version {version!r}"
        )
    if package_version != version:
        raise ReleaseError(
            f"{package_json} version {package_version!r} does not match tag version {version!r}"
        )
    notes = extract_changelog_section(changelog, version)
    return version, prerelease, notes


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True, help="release tag, for example v0.1.0")
    parser.add_argument(
        "--changelog",
        type=Path,
        default=REPO_ROOT / "CHANGELOG.md",
        help="path to CHANGELOG.md",
    )
    parser.add_argument(
        "--version-file",
        type=Path,
        default=REPO_ROOT / "internal/platform/version/version.go",
        help="path to Go version source",
    )
    parser.add_argument(
        "--package-json",
        type=Path,
        default=REPO_ROOT / "web/package.json",
        help="path to web/package.json",
    )
    parser.add_argument(
        "--notes-out",
        type=Path,
        help="write release notes to this file instead of stdout",
    )
    parser.add_argument(
        "--github-output",
        type=Path,
        help="append version and prerelease outputs for GitHub Actions",
    )
    args = parser.parse_args(argv)

    try:
        version, prerelease, notes = load_release(
            args.tag, args.changelog, args.version_file, args.package_json
        )
    except ReleaseError as exc:
        print(f"release metadata error: {exc}", file=sys.stderr)
        return 1

    if args.notes_out:
        args.notes_out.parent.mkdir(parents=True, exist_ok=True)
        args.notes_out.write_text(notes, encoding="utf-8")
    else:
        sys.stdout.write(notes)

    if args.github_output:
        args.github_output.parent.mkdir(parents=True, exist_ok=True)
        with args.github_output.open("a", encoding="utf-8") as output:
            output.write(f"version={version}\n")
            output.write(f"prerelease={'true' if prerelease else 'false'}\n")

    print(f"Validated release v{version}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
