from __future__ import annotations

import hashlib
import importlib.util
import json
from pathlib import Path
import sys
import tempfile
import unittest

SCRIPT_PATH = Path(__file__).resolve().parent / "build-mobile-release-json.py"
SPEC = importlib.util.spec_from_file_location("build_mobile_release_json", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
MODULE = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = MODULE
SPEC.loader.exec_module(MODULE)


class BuildMobileReleaseJsonTest(unittest.TestCase):
    def test_generates_canonical_manifest_with_verified_checksums(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            apk = root / "aura-mobile-directFoss.apk"
            payload = b"PK\x03\x04signed-apk-fixture"
            apk.write_bytes(payload)
            expected_sha = hashlib.sha256(payload).hexdigest()
            checksums = root / "SHA256SUMS.txt"
            checksums.write_text(f"{expected_sha}  aura-mobile-directFoss.apk\n", encoding="utf-8")
            output = root / "mobile-release.json"

            rc = MODULE.main(
                [
                    "--apk-path",
                    str(apk),
                    "--checksums-path",
                    str(checksums),
                    "--version-code",
                    "42",
                    "--version-name",
                    "0.2.0",
                    "--tag",
                    "v0.2.0",
                    "--repo",
                    "anggasct/aura",
                    "--signing-cert-sha256",
                    "AB" * 32,
                    "--pub-date",
                    "2026-12-20T00:00:00Z",
                    "--notes",
                    "Release notes",
                    "--output",
                    str(output),
                ],
            )
            self.assertEqual(rc, 0)
            parsed = json.loads(output.read_text(encoding="utf-8"))
            self.assertEqual(
                parsed,
                {
                    "schema_version": 1,
                    "version_code": 42,
                    "version_name": "0.2.0",
                    "tag": "v0.2.0",
                    "apk_filename": "aura-mobile-directFoss.apk",
                    "apk_url": "https://github.com/anggasct/aura/releases/download/v0.2.0/aura-mobile-directFoss.apk",
                    "sha256": expected_sha,
                    "signing_cert_sha256": "ab" * 32,
                    "pub_date": "2026-12-20T00:00:00Z",
                    "notes": "Release notes",
                },
            )

    def test_honors_source_date_epoch(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            apk = root / "aura-mobile-debug.apk"
            apk.write_bytes(b"fixture")
            manifest = MODULE.build_mobile_release_manifest(
                MODULE.MobileReleaseManifestInput(
                    apk_path=apk,
                    version_code=7,
                    version_name="0.1.0+abc123456",
                    tag="mobile-latest",
                    repo="anggasct/aura",
                    signing_cert_sha256="c" * 64,
                ),
                source_date_epoch="1797724800",
            )
            self.assertEqual(manifest["version_name"], "0.1.0+abc123456")
            self.assertEqual(manifest["pub_date"], "2026-12-20T00:00:00Z")

    def test_rejects_checksums_mismatch(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            apk = root / "aura-mobile-directFoss.apk"
            apk.write_bytes(b"real-bytes")
            checksums = root / "SHA256SUMS.txt"
            checksums.write_text(f"{'0' * 64}  aura-mobile-directFoss.apk\n", encoding="utf-8")
            with self.assertRaises(MODULE.ManifestValidationError):
                MODULE.build_mobile_release_manifest(
                    MODULE.MobileReleaseManifestInput(
                        apk_path=apk,
                        checksums_path=checksums,
                        version_code=12,
                        version_name="0.2.0",
                        tag="v0.2.0",
                        repo="anggasct/aura",
                        signing_cert_sha256="a" * 64,
                    ),
                )

    def test_rejects_invalid_version_code_filename_and_cert(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            apk = root / "aura-mobile-directFoss.apk"
            apk.write_bytes(b"bytes")
            with self.assertRaises(MODULE.ManifestValidationError):
                MODULE.build_mobile_release_manifest(
                    MODULE.MobileReleaseManifestInput(
                        apk_path=apk,
                        version_code=0,
                        version_name="0.2.0",
                        tag="v0.2.0",
                        repo="anggasct/aura",
                        signing_cert_sha256="a" * 64,
                    ),
                )
            with self.assertRaises(MODULE.ManifestValidationError):
                MODULE.build_mobile_release_manifest(
                    MODULE.MobileReleaseManifestInput(
                        apk_path=apk,
                        apk_filename="../evil.apk",
                        version_code=1,
                        version_name="0.2.0",
                        tag="v0.2.0",
                        repo="anggasct/aura",
                        signing_cert_sha256="a" * 64,
                    ),
                )
            with self.assertRaises(MODULE.ManifestValidationError):
                MODULE.build_mobile_release_manifest(
                    MODULE.MobileReleaseManifestInput(
                        apk_path=apk,
                        version_code=1,
                        version_name="0.2.0",
                        tag="v0.2.0",
                        repo="anggasct/aura",
                        signing_cert_sha256="not-hex",
                    ),
                )


if __name__ == "__main__":
    unittest.main()
