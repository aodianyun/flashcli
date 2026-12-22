"""Shared fixtures for native Windows E2E acceptance."""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

import pytest

from support.paths import ROOT


@pytest.fixture(scope="session")
def windows_flashcli(tmp_path_factory: pytest.TempPathFactory) -> Path:
    raw = os.environ.get("FLASHCLI_GO_BIN", "").strip()
    if raw and Path(raw).is_file():
        return Path(raw)
    out = tmp_path_factory.mktemp("win-bin") / "flashcli.exe"
    proc = subprocess.run(
        ["go", "build", "-o", str(out), "./cmd/flashcli"],
        cwd=ROOT / "go",
        capture_output=True,
        text=True,
        timeout=300,
    )
    if proc.returncode != 0:
        pytest.fail(f"windows go build failed: {proc.stderr[-2000:]}")
    return out
