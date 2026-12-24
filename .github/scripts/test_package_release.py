#!/usr/bin/env python3
"""Unit tests for release archive creation and safety checks."""

from __future__ import annotations

import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS_DIR))

import package_release  # noqa: E402
from release_meta import ReleaseError  # noqa: E402


class PackageReleaseTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()

    def test_validate_version(self) -> None:
        self.assertEqual(package_release.validate_version("v0.2.0"), "0.2.0")
        self.assertEqual(package_release.validate_version("0.2.0"), "0.2.0")
        self.assertEqual(package_release.validate_version("0.2.0-rc.1"), "0.2.0-rc.1")
        self.assertEqual(package_release.validate_version("v0.2.0-rc01"), "0.2.0-rc01")
        for invalid in ("0.2.0-rc.01", "v0.2.0-01", "v0.2", "v01.2.0"):
            with self.subTest(invalid=invalid):
                with self.assertRaises(ReleaseError):
                    package_release.validate_version(invalid)

    def test_prepare_out_dir_preserves_unrelated_files(self) -> None:
        output = self.repo / "dist"
        output.mkdir()
        for name in (
            "keep.txt",
            "atrium_0.2.0_old.tar.gz",
            "atrium_0.1.0_linux_amd64.tar.gz",
            "atrium_0.2.0_checksums.txt",
        ):
            (output / name).write_text("sentinel", encoding="utf-8")

        resolved = package_release.prepare_out_dir(
            Path("dist"), self.repo, "0.2.0"
        )
        self.assertEqual(resolved, output.resolve())
        self.assertTrue((output / "keep.txt").is_file())
        self.assertTrue((output / "atrium_0.1.0_linux_amd64.tar.gz").is_file())
        self.assertFalse((output / "atrium_0.2.0_old.tar.gz").exists())
        self.assertFalse((output / "atrium_0.2.0_checksums.txt").exists())

    def test_prepare_out_dir_rejects_repository_ancestors(self) -> None:
        for out_dir in (Path("."), Path(".."), Path("/")):
            with self.subTest(out_dir=out_dir):
                with self.assertRaises(ReleaseError):
                    package_release.prepare_out_dir(out_dir, self.repo, "0.2.0")

    def test_archives_are_deterministic_and_keep_file_modes(self) -> None:
        stage = self.root / "stage"
        stage.mkdir()
        binary = stage / "atrium"
        binary.write_bytes(b"binary-data")
        binary.chmod(0o755)
        readme = stage / "README.md"
        readme.write_text("readme", encoding="utf-8")
        readme.chmod(0o644)

        tar_one = self.root / "one.tar.gz"
        tar_two = self.root / "two.tar.gz"
        package_release.create_tar_gz(stage, tar_one, "atrium_top")
        package_release.create_tar_gz(stage, tar_two, "atrium_top")
        self.assertEqual(tar_one.read_bytes(), tar_two.read_bytes())
        with tarfile.open(tar_one, "r:gz") as archive:
            members = {member.name: member for member in archive.getmembers()}
            self.assertIn("atrium_top", members)
            self.assertEqual(members["atrium_top/atrium"].mode, 0o755)
            self.assertEqual(members["atrium_top/README.md"].mode, 0o644)
            self.assertEqual(members["atrium_top/atrium"].mtime, 0)

        zip_one = self.root / "one.zip"
        zip_two = self.root / "two.zip"
        package_release.create_zip(stage, zip_one, "atrium_top")
        package_release.create_zip(stage, zip_two, "atrium_top")
        self.assertEqual(zip_one.read_bytes(), zip_two.read_bytes())
        with zipfile.ZipFile(zip_one) as archive:
            self.assertEqual(sorted(archive.namelist()), ["atrium_top/README.md", "atrium_top/atrium"])
            self.assertEqual(archive.read("atrium_top/atrium"), b"binary-data")

    def test_package_release_requires_license(self) -> None:
        (self.repo / "web" / "dist").mkdir(parents=True)
        (self.repo / "web" / "dist" / "index.html").write_text(
            "index", encoding="utf-8"
        )
        (self.repo / "README.md").write_text("readme", encoding="utf-8")
        (self.repo / "CHANGELOG.md").write_text("changelog", encoding="utf-8")
        with self.assertRaisesRegex(ReleaseError, "LICENSE"):
            package_release.package_release(
                "0.2.0",
                "commit",
                "2026-12-24T00:00:00Z",
                Path("dist"),
                self.repo,
            )

    def test_checksums_are_written_and_verified(self) -> None:
        output = self.root / "checksums"
        output.mkdir()
        archive = output / "atrium_0.2.0_linux_amd64.tar.gz"
        archive.write_bytes(b"archive")
        checksum_file = package_release.write_checksums(output, "0.2.0")
        self.assertTrue(checksum_file.is_file())
        package_release.verify_checksums(checksum_file)

        archive.write_bytes(b"tampered")
        with self.assertRaisesRegex(ReleaseError, "checksum mismatch"):
            package_release.verify_checksums(checksum_file)


if __name__ == "__main__":
    unittest.main()
