#!/usr/bin/env python3
"""Unit tests for release metadata validation."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS_DIR))

import release_meta  # noqa: E402


class ReleaseMetaTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.changelog = self.root / "CHANGELOG.md"
        self.version_file = self.root / "version.go"
        self.package_json = self.root / "package.json"
        self.write_release("0.2.0")

    def write_release(
        self,
        version: str,
        *,
        go_version: str | None = None,
        package_version: str | None = None,
        changelog: str | None = None,
        section_date: str = "2026-12-24",
        section_body: str = "### Added\n\n- A change.",
    ) -> None:
        self.version_file.write_text(
            f'package version\n\nvar (\n\tVersion = "{go_version or version}"\n)\n',
            encoding="utf-8",
        )
        self.package_json.write_text(
            json.dumps({"name": "atrium-web", "version": package_version or version}),
            encoding="utf-8",
        )
        if changelog is None:
            changelog = (
                "# Changelog\n\n"
                "## [Unreleased]\n\n"
                f"## [{version}] - {section_date}\n\n"
                f"{section_body}\n\n"
                "[0.1.0]: https://example.test/v0.1.0\n"
            )
        self.changelog.write_text(changelog, encoding="utf-8")

    def args(self, tag: str) -> list[str]:
        return [
            "--tag",
            tag,
            "--changelog",
            str(self.changelog),
            "--version-file",
            str(self.version_file),
            "--package-json",
            str(self.package_json),
        ]

    def test_loads_release_notes_and_metadata(self) -> None:
        notes_out = self.root / "notes" / "release.md"
        github_output = self.root / "github-output.txt"
        result = subprocess.run(
            [
                sys.executable,
                str(SCRIPTS_DIR / "release_meta.py"),
                *self.args("v0.2.0"),
                "--notes-out",
                str(notes_out),
                "--github-output",
                str(github_output),
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Validated release v0.2.0", result.stderr)
        self.assertEqual(
            notes_out.read_text(encoding="utf-8"),
            "### Added\n\n- A change.\n",
        )
        self.assertEqual(
            github_output.read_text(encoding="utf-8"),
            "version=0.2.0\nprerelease=false\n",
        )

    def test_prerelease_tag_is_flagged(self) -> None:
        self.write_release("0.2.0-rc.1")
        version, prerelease, notes = release_meta.load_release(
            "v0.2.0-rc.1", self.changelog, self.version_file, self.package_json
        )
        self.assertEqual(version, "0.2.0-rc.1")
        self.assertTrue(prerelease)
        self.assertIn("A change", notes)

    def test_rejects_invalid_tag(self) -> None:
        with self.assertRaisesRegex(release_meta.ReleaseError, "semantic version"):
            release_meta.parse_tag("0.2.0")

    def test_rejects_leading_zero_in_numeric_prerelease_identifiers(self) -> None:
        for tag in ("v0.2.0-01", "v0.2.0-rc.01"):
            with self.subTest(tag=tag):
                with self.assertRaisesRegex(
                    release_meta.ReleaseError, "semantic version"
                ):
                    release_meta.parse_tag(tag)
        for tag, expected in (
            ("v0.2.0-0", "0.2.0-0"),
            ("v0.2.0-rc.1", "0.2.0-rc.1"),
            ("v0.2.0-rc01", "0.2.0-rc01"),
        ):
            with self.subTest(tag=tag):
                version, prerelease = release_meta.parse_tag(tag)
                self.assertEqual(version, expected)
                self.assertTrue(prerelease)

    def test_preserves_mid_section_links_and_code_fence_headings(self) -> None:
        body = "\n".join(
            (
                "- before link",
                "[ref]: https://example.test",
                "- after link",
                "",
                "```md",
                "## not a heading",
                "```",
                "- after fence",
            )
        )
        self.write_release("0.2.0", section_body=body)
        notes = release_meta.extract_changelog_section(self.changelog, "0.2.0")
        self.assertIn("[ref]: https://example.test", notes)
        self.assertIn("- after link", notes)
        self.assertIn("## not a heading", notes)
        self.assertIn("- after fence", notes)
        self.assertNotIn("[0.1.0]:", notes)

    def test_rejects_version_mismatch(self) -> None:
        self.write_release("0.2.0", go_version="0.1.0")
        with self.assertRaisesRegex(release_meta.ReleaseError, "does not match"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )

    def test_rejects_package_version_mismatch(self) -> None:
        self.write_release("0.2.0", package_version="0.1.0")
        with self.assertRaisesRegex(release_meta.ReleaseError, "does not match"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )

    def test_rejects_missing_changelog_section(self) -> None:
        self.write_release("0.2.0", changelog="# Changelog\n\n## [Unreleased]\n")
        with self.assertRaisesRegex(release_meta.ReleaseError, "has no"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )

    def test_rejects_missing_or_invalid_date(self) -> None:
        self.write_release(
            "0.2.0",
            changelog="## [0.2.0]\n\n- A change.\n",
        )
        with self.assertRaisesRegex(release_meta.ReleaseError, "release date"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )
        self.write_release("0.2.0", section_date="2026-99-99")
        with self.assertRaisesRegex(release_meta.ReleaseError, "invalid"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )

    def test_rejects_empty_changelog_section(self) -> None:
        self.write_release("0.2.0", section_body="")
        with self.assertRaisesRegex(release_meta.ReleaseError, "empty"):
            release_meta.load_release(
                "v0.2.0", self.changelog, self.version_file, self.package_json
            )


if __name__ == "__main__":
    unittest.main()
