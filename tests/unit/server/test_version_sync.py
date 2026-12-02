"""Version single-sourcing checks for the HTTP contract and desktop package."""

from __future__ import annotations

import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]


def test_openapi_info_version_matches_project_version():
    project = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    version = re.search(r'(?m)^version\s*=\s*"([^"]+)"', project)
    assert version, "pyproject.toml has no [project].version"

    spec = (ROOT / "go/internal/server/openapi.yaml").read_text(encoding="utf-8")
    info = re.search(r'(?m)^  version:\s*"?([^"\n]+)"?\s*$', spec)
    assert info, "openapi.yaml has no info.version"
    assert info.group(1).strip() == version.group(1), (
        "openapi.yaml info.version must match pyproject.toml; bump both"
    )


def test_desktop_version_matches_project_prefix():
    project = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    version = re.search(r'(?m)^version\s*=\s*"([^"]+)"', project)
    assert version, "pyproject.toml has no [project].version"
    prefix = ".".join(version.group(1).split(".")[:3])

    cargo = (ROOT / "desktop" / "Cargo.toml").read_text(encoding="utf-8")
    cargo_version = re.search(r'(?m)^version\s*=\s*"([^"]+)"', cargo)
    assert cargo_version, "desktop/Cargo.toml has no version"
    assert cargo_version.group(1) == prefix, (
        "desktop/Cargo.toml version must match the pyproject prefix; bump both"
    )
