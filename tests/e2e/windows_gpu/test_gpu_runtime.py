"""Native Windows real-GPU acceptance: doctor detects CUDA and the Windows env key."""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

import pytest

from support.acceptance import run_cli
from support.paths import ROOT


@pytest.fixture(scope="session")
def windows_flashcli(tmp_path_factory: pytest.TempPathFactory) -> Path:
    raw = os.environ.get("FLASHCLI_GO_BIN", "").strip()
    if raw and Path(raw).is_file():
        return Path(raw)
    out = tmp_path_factory.mktemp("win-gpu-bin") / "flashcli.exe"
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


def test_windows_doctor_reports_real_gpu(
    windows_flashcli: Path, tmp_path: Path
) -> None:
    env = dict(os.environ)
    env.update(
        {
            "FLASHCLI_HOME": str(tmp_path / "home"),
            "FLASHCLI_SKIP_WEIGHTS": "1",
            "PYTHONUNBUFFERED": "1",
        }
    )
    proc = run_cli(windows_flashcli, env, "doctor", timeout=120)
    assert proc.returncode == 0, proc.stdout[-3000:] + proc.stderr[-3000:]
    output = proc.stdout + proc.stderr
    assert "[ok] nvidia-smi" in output, output[-3000:]
    assert "[ok] accelerator" in output, output[-3000:]
    assert "env-key" in output and "-windows-" in output, output[-3000:]
