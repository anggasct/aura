#!/usr/bin/env python3
from __future__ import annotations

import argparse
from dataclasses import dataclass
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile
from urllib.parse import quote

SCHEMA_VERSION = 1
SAFE_APK_FILENAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,120}\.apk$")
HEX_SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
REPO_RE = re.compile(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$")
TAG_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
CHECKSUM_LINE_RE = re.compile(r"^([0-9a-fA-F]{64})\s+\*?(\S+)$")


class ManifestValidationError(ValueError):
    pass


@dataclass(frozen=True, slots=True)
class MobileReleaseManifestInput:
    apk_path: Path
    version_code: int
    version_name: str
    tag: str
    repo: str
    signing_cert_sha256: str
    notes: str = ""
    apk_filename: str | None = None
    checksums_path: Path | None = None
    pub_date: str | None = None


def compute_file_sha256(path: Path) -> str:
    if not path.is_file():
        raise ManifestValidationError(f"APK file does not exist: {path.name}")
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        while True:
            chunk = handle.read(65536)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def parse_checksums_for_filename(checksums_path: Path, filename: str) -> str:
    if not checksums_path.is_file():
        raise ManifestValidationError(f"Checksums file does not exist: {checksums_path.name}")
    matched: str | None = None
    for raw_line in checksums_path.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line:
            continue
        match = CHECKSUM_LINE_RE.match(line)
        if not match:
            continue
        entry_digest = match.group(1).lower()
        entry_name = match.group(2)
        if entry_name == filename:
            if matched is not None and matched != entry_digest:
                raise ManifestValidationError(f"Conflicting SHA256SUMS entries for {filename}")
            matched = entry_digest
    if matched is None:
        raise ManifestValidationError(f"Filename {filename} not found in SHA256SUMS.txt")
    return matched


def resolve_pub_date(explicit_pub_date: str | None, source_date_epoch: str | None = None) -> str:
    if explicit_pub_date is not None and explicit_pub_date.strip():
        candidate = explicit_pub_date.strip()
        normalized = candidate[:-1] + "+00:00" if candidate.endswith("Z") else candidate
        try:
            parsed = datetime.fromisoformat(normalized)
        except ValueError as err:
            raise ManifestValidationError("Invalid RFC3339 pub_date") from err
        if parsed.tzinfo is None:
            raise ManifestValidationError("pub_date must include a UTC timezone")
        return parsed.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    if source_date_epoch is not None and source_date_epoch.strip():
        try:
            epoch_seconds = int(source_date_epoch.strip())
        except ValueError as err:
            raise ManifestValidationError("Invalid SOURCE_DATE_EPOCH value") from err
        return datetime.fromtimestamp(epoch_seconds, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def validate_safe_apk_filename(filename: str) -> str:
    cleaned = filename.strip()
    if ".." in cleaned or "/" in cleaned or "\\" in cleaned or not SAFE_APK_FILENAME_RE.match(cleaned):
        raise ManifestValidationError(f"Unsafe APK filename: {cleaned!r}")
    return cleaned


def validate_hex_sha256(value: str, field_name: str) -> str:
    normalized = value.strip().lower()
    if not HEX_SHA256_RE.match(normalized):
        raise ManifestValidationError(f"{field_name} must be a 64-character hex SHA-256 digest")
    return normalized


def build_mobile_release_manifest(
    params: MobileReleaseManifestInput,
    source_date_epoch: str | None = None,
) -> dict[str, int | str]:
    if params.version_code <= 0:
        raise ManifestValidationError("version_code must be a positive integer")
    version_name = params.version_name.strip()
    if not version_name:
        raise ManifestValidationError("version_name must not be empty")
    tag = params.tag.strip()
    if not TAG_RE.match(tag):
        raise ManifestValidationError(f"Invalid release tag: {tag!r}")
    repo = params.repo.strip()
    if not REPO_RE.match(repo):
        raise ManifestValidationError(f"Invalid GitHub repository slug: {repo!r}")

    apk_filename = validate_safe_apk_filename(params.apk_filename or params.apk_path.name)
    signing_cert_sha256 = validate_hex_sha256(params.signing_cert_sha256, "signing_cert_sha256")
    apk_sha256 = validate_hex_sha256(compute_file_sha256(params.apk_path), "sha256")

    if params.checksums_path is not None:
        checksums_digest = parse_checksums_for_filename(params.checksums_path, apk_filename)
        if checksums_digest != apk_sha256:
            raise ManifestValidationError(
                f"APK SHA-256 ({apk_sha256}) does not match SHA256SUMS.txt ({checksums_digest})",
            )

    pub_date = resolve_pub_date(params.pub_date, source_date_epoch=source_date_epoch)
    apk_url = f"https://github.com/{repo}/releases/download/{quote(tag, safe='')}/{quote(apk_filename, safe='')}"

    return {
        "schema_version": SCHEMA_VERSION,
        "version_code": params.version_code,
        "version_name": version_name,
        "tag": tag,
        "apk_filename": apk_filename,
        "apk_url": apk_url,
        "sha256": apk_sha256,
        "signing_cert_sha256": signing_cert_sha256,
        "pub_date": pub_date,
        "notes": params.notes.strip(),
    }


def write_manifest_atomic(output_path: Path, manifest: dict[str, int | str]) -> None:
    output_path.parent.mkdir(parents=True, exist_ok=True)
    rendered = json.dumps(manifest, indent=2, ensure_ascii=False) + "\n"
    fd, tmp_name = tempfile.mkstemp(dir=output_path.parent, prefix=".mobile-release-", suffix=".tmp")
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(rendered)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_path, output_path)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Generate canonical mobile-release.json for Android directFoss releases.")
    parser.add_argument("--apk-path", type=Path, required=True)
    parser.add_argument("--checksums-path", type=Path, default=None)
    parser.add_argument("--version-code", type=int, required=True)
    parser.add_argument("--version-name", type=str, required=True)
    parser.add_argument("--tag", type=str, required=True)
    parser.add_argument("--repo", type=str, required=True)
    parser.add_argument("--apk-filename", type=str, default=None)
    parser.add_argument("--signing-cert-sha256", type=str, required=True)
    parser.add_argument("--pub-date", type=str, default=None)
    parser.add_argument("--notes", type=str, default="")
    parser.add_argument("--notes-file", type=Path, default=None)
    parser.add_argument("--output", type=Path, required=True)
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    notes = args.notes
    if args.notes_file is not None:
        notes = args.notes_file.read_text(encoding="utf-8")
    manifest = build_mobile_release_manifest(
        MobileReleaseManifestInput(
            apk_path=args.apk_path,
            checksums_path=args.checksums_path,
            version_code=args.version_code,
            version_name=args.version_name,
            tag=args.tag,
            repo=args.repo,
            apk_filename=args.apk_filename,
            signing_cert_sha256=args.signing_cert_sha256,
            pub_date=args.pub_date,
            notes=notes,
        ),
        source_date_epoch=os.environ.get("SOURCE_DATE_EPOCH"),
    )
    write_manifest_atomic(args.output, manifest)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except ManifestValidationError as exc:
        print(f"error: {exc}", file=sys.stderr)
        raise SystemExit(1) from exc
