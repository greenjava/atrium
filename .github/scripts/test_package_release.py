#!/usr/bin/env python3
"""Unit tests for release archive creation and safety checks."""

from __future__ import annotations

import shutil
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
            "atrium_0.2.0_old.deb",
            "atrium_0.2.0_windows_amd64_setup.msi",
            "atrium_0.1.0_linux_amd64.tar.gz",
            "atrium_0.1.0_linux_amd64.deb",
            "atrium_0.2.0_checksums.txt",
        ):
            (output / name).write_text("sentinel", encoding="utf-8")

        resolved = package_release.prepare_out_dir(
            Path("dist"), self.repo, "0.2.0"
        )
        self.assertEqual(resolved, output.resolve())
        self.assertTrue((output / "keep.txt").is_file())
        self.assertTrue((output / "atrium_0.1.0_linux_amd64.tar.gz").is_file())
        self.assertTrue((output / "atrium_0.1.0_linux_amd64.deb").is_file())
        self.assertFalse((output / "atrium_0.2.0_old.tar.gz").exists())
        self.assertFalse((output / "atrium_0.2.0_old.deb").exists())
        self.assertFalse((output / "atrium_0.2.0_windows_amd64_setup.msi").exists())
        self.assertFalse((output / "atrium_0.2.0_checksums.txt").exists())

    def test_prepare_docker_context(self) -> None:
        context = self.repo / "docker-context"
        context.mkdir()
        (context / "keep.txt").write_text("sentinel", encoding="utf-8")
        stale = context / "amd64"
        stale.mkdir()
        (stale / "atrium").write_bytes(b"old")

        resolved = package_release.prepare_docker_context(
            Path("docker-context"), self.repo
        )
        self.assertEqual(resolved, context.resolve())
        self.assertTrue((context / "keep.txt").is_file())
        self.assertFalse(stale.exists())
        self.assertTrue((context / "data" / "README.txt").is_file())
        for out_dir in (Path("."), Path(".."), Path("/")):
            with self.subTest(out_dir=out_dir):
                with self.assertRaises(ReleaseError):
                    package_release.prepare_docker_context(out_dir, self.repo)

    def test_render_template_rejects_unresolved_placeholders(self) -> None:
        template = self.root / "template.yaml"
        template.write_text("value: @KNOWN@\nunknown: @MISSING@\n", encoding="utf-8")
        with self.assertRaisesRegex(ReleaseError, "@MISSING@"):
            package_release.render_template(template, {"KNOWN": "ok"})

    @unittest.skipUnless(shutil.which("nfpm"), "nfpm is not installed")
    def test_nfpm_templates_build_deb_rpm_and_msi(self) -> None:
        repo_root = SCRIPTS_DIR.parents[1]
        output = self.root / "packages"
        output.mkdir()
        for goos, goarch, binary in (
            ("linux", "amd64", "atrium"),
            ("windows", "amd64", "atrium.exe"),
        ):
            stage = self.root / f"stage-{goos}-{goarch}"
            stage.mkdir()
            for name in (binary, "atrium-tray.exe" if goos == "windows" else "atrium-tray"):
                executable = stage / name
                executable.write_bytes(b"package-test-binary")
                executable.chmod(0o755)
            if goos == "linux":
                package_release.build_linux_packages(
                    "0.1.0", goarch, stage, output, repo_root
                )
                for extension in ("deb", "rpm"):
                    artifact = output / f"atrium_0.1.0_linux_{goarch}.{extension}"
                    self.assertGreater(artifact.stat().st_size, 0)
            else:
                package_release.build_windows_installer(
                    "0.1.0", goarch, stage, output, repo_root
                )
                artifact = output / f"atrium_0.1.0_windows_{goarch}_setup.msi"
                self.assertEqual(artifact.read_bytes()[:4], b"\xd0\xcf\x11\xe0")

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

    def test_macos_tray_requires_prebuilt_binary_and_builds_app_bundle(self) -> None:
        repo_root = SCRIPTS_DIR.parents[1]
        stage = self.root / "mac-stage"
        stage.mkdir()
        with self.assertRaisesRegex(ReleaseError, "prebuilt"):
            package_release.build_tray(
                "0.1.0",
                "commit",
                "2026-12-24T00:00:00Z",
                "darwin",
                "amd64",
                stage,
                repo_root,
                None,
            )

        prebuilt_root = self.root / "prebuilt"
        source = prebuilt_root / "darwin_amd64" / "atrium-tray"
        source.parent.mkdir(parents=True)
        source.write_bytes(b"mac-tray-binary")
        package_release.build_tray(
            "0.2.0-rc.1",
            "commit",
            "2026-12-24T00:00:00Z",
            "darwin",
            "amd64",
            stage,
            repo_root,
            prebuilt_root,
        )
        contents = stage / "Atrium.app" / "Contents"
        bundled = contents / "MacOS" / "atrium-tray"
        self.assertEqual(bundled.read_bytes(), b"mac-tray-binary")
        self.assertTrue(bundled.stat().st_mode & 0o111)
        plist = (contents / "Info.plist").read_text(encoding="utf-8")
        self.assertIn(
            "<key>CFBundleShortVersionString</key>\n  <string>0.2.0</string>",
            plist,
        )
        self.assertIn(
            "<key>CFBundleVersion</key>\n  <string>0.2.0</string>",
            plist,
        )
        self.assertNotIn("0.2.0-rc.1", plist)
        self.assertNotIn("@BUILD_VERSION@", plist)
        self.assertIn(
            "<key>LSMinimumSystemVersion</key>\n  <string>12.0</string>",
            plist,
        )
        self.assertTrue((contents / "Resources" / "AppIcon.icns").is_file())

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
        for name in (
            "atrium_0.2.0_linux_amd64.tar.gz",
            "atrium_0.2.0_linux_amd64.deb",
            "atrium_0.2.0_linux_amd64.rpm",
            "atrium_0.2.0_windows_amd64.zip",
            "atrium_0.2.0_windows_amd64_setup.msi",
        ):
            (output / name).write_bytes(name.encode("utf-8"))
        checksum_file = package_release.write_checksums(output, "0.2.0")
        self.assertTrue(checksum_file.is_file())
        lines = checksum_file.read_text(encoding="utf-8").splitlines()
        self.assertEqual(len(lines), 5)
        package_release.verify_checksums(checksum_file)

        (output / "atrium_0.2.0_linux_amd64.deb").write_bytes(b"tampered")
        with self.assertRaisesRegex(ReleaseError, "checksum mismatch"):
            package_release.verify_checksums(checksum_file)


if __name__ == "__main__":
    unittest.main()
