"""Deterministic wheel fixtures installed through a real venv pip boundary."""

from __future__ import annotations

import base64
import hashlib
import subprocess
import zipfile
from pathlib import Path


def _record_row(path: str, contents: bytes) -> str:
    digest = base64.urlsafe_b64encode(hashlib.sha256(contents).digest()).decode(
        "ascii"
    )
    return f"{path},sha256={digest.rstrip('=')},{len(contents)}"


def build_py3_none_any_wheel(
    directory: Path,
    *,
    name: str,
    version: str,
    data_files: dict[str, bytes] | None = None,
    site_files: dict[str, bytes] | None = None,
    top_level: tuple[str, ...] = (),
) -> Path:
    """Build a valid local wheel with real RECORD hashes and payload files."""
    dist_name = name.replace("-", "_")
    dist_info = f"{dist_name}-{version}.dist-info"
    data_root = f"{dist_name}-{version}.data/data"
    archive: dict[str, bytes] = {}
    for recorded_path, contents in (site_files or {}).items():
        archive[recorded_path] = contents
    for recorded_path, contents in (data_files or {}).items():
        archive[f"{data_root}/{recorded_path}"] = contents
    archive[f"{dist_info}/METADATA"] = (
        f"Metadata-Version: 2.1\nName: {name}\nVersion: {version}\n".encode()
    )
    archive[f"{dist_info}/WHEEL"] = (
        "Wheel-Version: 1.0\n"
        "Generator: flashcli-tests\n"
        "Root-Is-Purelib: true\n"
        "Tag: py3-none-any\n"
    ).encode()
    archive[f"{dist_info}/top_level.txt"] = "".join(
        f"{root}\n" for root in top_level
    ).encode()

    record_rows = [_record_row(path, contents) for path, contents in archive.items()]
    record_path = f"{dist_info}/RECORD"
    record_rows.append(f"{record_path},,")
    archive[record_path] = ("\n".join(record_rows) + "\n").encode()

    wheel = directory / f"{dist_name}-{version}-py3-none-any.whl"
    with zipfile.ZipFile(wheel, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        for path, contents in archive.items():
            zf.writestr(path, contents)
    return wheel


def install_local_wheel(python: Path, wheel: Path) -> None:
    """Install one local wheel with pip, without dependency resolution or network."""
    subprocess.run(
        [
            str(python),
            "-m",
            "pip",
            "install",
            "--disable-pip-version-check",
            "--no-deps",
            "--no-index",
            str(wheel),
        ],
        check=True,
        capture_output=True,
        text=True,
        timeout=120,
    )
