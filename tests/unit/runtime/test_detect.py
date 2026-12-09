"""nvidia-smi resolution and driver CUDA-version parsing.

The probe binary is not always on PATH: WSL2 keeps the Windows driver under
/usr/lib/wsl/lib, and the host re-execs the bundle with the inherited PATH.
These tests pin the resolution order and the banner formats it must accept.
"""

from __future__ import annotations

import subprocess
from pathlib import Path

import pytest

from flashcli_bundle.runtime import detect


@pytest.fixture(autouse=True)
def _clear_cuda_env(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("FLASHCLI_CUDA_TAG", raising=False)


def _stub_smi(path: Path) -> Path:
    path.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    path.chmod(0o755)
    return path


def test_nvidia_smi_path_prefers_path_lookup(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    on_path = _stub_smi(tmp_path / "nvidia-smi")
    monkeypatch.setattr(detect.shutil, "which", lambda name: str(on_path))
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(tmp_path / "missing"),))
    assert detect.nvidia_smi_path() == str(on_path)


def test_nvidia_smi_path_falls_back_to_wsl_driver_mount(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    wsl_smi = _stub_smi(tmp_path / "nvidia-smi")
    monkeypatch.setattr(detect.shutil, "which", lambda name: None)
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(wsl_smi),))
    assert detect.nvidia_smi_path() == str(wsl_smi)


def test_nvidia_smi_path_none_without_driver(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(detect.shutil, "which", lambda name: None)
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(tmp_path / "absent"),))
    assert detect.nvidia_smi_path() is None


@pytest.mark.parametrize(
    ("banner", "want"),
    [
        ("| NVIDIA-SMI 550.54.14   Driver Version: 550.54.14   CUDA Version: 12.4 |", (12, 4)),
        (
            "| NVIDIA-SMI 615.78.03   KMD Version: 617.31   CUDA UMD Version: 13.4 |",
            (13, 4),
        ),
        ("+-----------------------------------------------------------------------------+", None),
        ("", None),
    ],
)
def test_parse_cuda_version(banner: str, want: tuple[int, int] | None) -> None:
    assert detect.parse_cuda_version(banner) == want


def _fake_run(stdout: str, seen: list[list[str]]):
    def run(argv, **kwargs):  # noqa: ANN001, ANN202 - mirrors subprocess.run
        seen.append(list(argv))
        return subprocess.CompletedProcess(argv, 0, stdout=stdout, stderr="")

    return run


def test_detect_cuda_tag_from_nvidia_smi_uses_umd_banner(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    wsl_smi = _stub_smi(tmp_path / "nvidia-smi")
    seen: list[list[str]] = []
    monkeypatch.setattr(detect.shutil, "which", lambda name: None)
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(wsl_smi),))
    monkeypatch.setattr(
        detect.subprocess,
        "run",
        _fake_run(
            "| NVIDIA-SMI 615.78.03   Driver Version: 617.31   CUDA UMD Version: 13.4 |",
            seen,
        ),
    )
    assert detect.detect_cuda_tag_from_nvidia_smi() == "130"
    assert seen == [[str(wsl_smi)]]


def test_detect_gpu_reads_wsl_driver_mount(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    wsl_smi = _stub_smi(tmp_path / "nvidia-smi")
    seen: list[list[str]] = []
    # No PATH entry for nvidia-smi or nvcc: the WSL driver mount is the only
    # probe source left, which is the reported host failure.
    monkeypatch.setattr(detect.shutil, "which", lambda name: None)
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(wsl_smi),))
    monkeypatch.setattr(detect.platform, "machine", lambda: "aarch64")
    monkeypatch.setattr(
        detect.subprocess,
        "run",
        _fake_run(
            "NVIDIA RTX Spark N1X (6144-core Blackwell RTX GPU), 12.1, 617.31\n",
            seen,
        ),
    )

    info = detect.detect_gpu()

    assert info is not None
    assert info.sm == "121"
    assert info.arch == "aarch64"
    assert info.os_name == "linux"
    assert info.driver_version == "617.31"
    assert info.gpu_name == "NVIDIA RTX Spark N1X (6144-core Blackwell RTX GPU)"
    assert seen[0][0] == str(wsl_smi)


def test_detect_gpu_none_without_smi(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(detect.shutil, "which", lambda name: None)
    monkeypatch.setattr(detect, "NVIDIA_SMI_FALLBACKS", (str(tmp_path / "absent"),))
    assert detect.detect_gpu() is None
