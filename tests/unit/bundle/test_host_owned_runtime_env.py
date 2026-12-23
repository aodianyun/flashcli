"""The Go host owns runtime-cell selection; infer consumes the injected key."""

from __future__ import annotations

from types import SimpleNamespace

import pytest

from flashcli_bundle.cuda_userland import resolve_artifact_cuda_tag
from flashcli_bundle.manifest_ext import bundle_torch_index, resolve_bundle_env_key
from flashcli_bundle.runtime import detect
from flashcli_bundle.runtime.detect import torch_index_for_cuda_tag
from flashcli_bundle.runtime_env import env_key_is_cuda, runtime_cuda_tag

AMD_KEY = "gfx1151-rocm102-linux-x86_64-py312"
INTEL_KEY = "xelpg-ze-windows-x86_64-py312"
CUDA_KEY = "sm120-cu130-linux-x86_64-py312"


def _bundle() -> SimpleNamespace:
    runtime = {key: f"runtime/{key}" for key in (AMD_KEY, INTEL_KEY, CUDA_KEY)}
    return SimpleNamespace(
        name="demo",
        raw={
            "runtime": runtime,
            "python_abi": "312",
            "python_dependencies": {"torch": "torch"},
            "environments": {
                INTEL_KEY: {
                    "runtime": runtime[INTEL_KEY],
                    "match": {"os": "windows", "arch": "x86_64", "python_abi": "312"},
                }
            },
        },
    )


@pytest.mark.parametrize("key", [AMD_KEY, INTEL_KEY])
def test_non_cuda_host_key_is_trusted_without_gpu_detection(
    monkeypatch: pytest.MonkeyPatch, key: str
) -> None:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", key)
    bundle = _bundle()
    assert resolve_bundle_env_key(bundle) == key  # type: ignore[arg-type]
    assert env_key_is_cuda(key) is False
    assert bundle_torch_index(bundle) == "cpu"  # type: ignore[arg-type]


def test_cuda_host_key_selects_cuda_index(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", CUDA_KEY)
    bundle = _bundle()
    assert resolve_bundle_env_key(bundle) == CUDA_KEY  # type: ignore[arg-type]
    assert env_key_is_cuda(CUDA_KEY) is True
    assert bundle_torch_index(bundle) == "cu128"  # type: ignore[arg-type]


def test_explicit_torch_index_still_wins_for_non_cuda(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", AMD_KEY)
    bundle = _bundle()
    bundle.raw["python_dependencies"] = {
        "torch": {"package": "torch", "index": "rocm7.0"}
    }
    assert bundle_torch_index(bundle) == "rocm7.0"  # type: ignore[arg-type]


def test_missing_host_key_fails_closed(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("FLASHCLI_RUNTIME_ENV_KEY", raising=False)
    monkeypatch.delenv("FLASHCLI_RUNTIME_CUDA_TAG", raising=False)
    with pytest.raises(RuntimeError, match="runtime selection is owned by the Go host"):
        resolve_bundle_env_key(_bundle())  # type: ignore[arg-type]
    with pytest.raises(RuntimeError, match="explicit gpu"):
        bundle_torch_index(_bundle())  # type: ignore[arg-type]


def test_unknown_host_key_fails_closed(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "not-a-declared-cell")
    with pytest.raises(RuntimeError, match="not declared by bundle"):
        resolve_bundle_env_key(_bundle())  # type: ignore[arg-type]


def test_symbolic_v4_cuda_key_uses_host_injected_tag(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    bundle = _bundle()
    bundle.raw["runtime"]["shared-nvidia"] = "runtime/shared"
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "shared-nvidia")
    monkeypatch.setenv("FLASHCLI_RUNTIME_CUDA_TAG", "130")
    assert resolve_bundle_env_key(bundle) == "shared-nvidia"  # type: ignore[arg-type]
    assert env_key_is_cuda("shared-nvidia") is True
    assert bundle_torch_index(bundle) == "cu128"  # type: ignore[arg-type]
    assert resolve_artifact_cuda_tag(bundle) == "130"  # type: ignore[arg-type]


def test_symbolic_cpu_key_does_not_probe_or_select_cuda(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    bundle = _bundle()
    bundle.raw["runtime"]["shared-cpu"] = "runtime/shared"
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "shared-cpu")
    monkeypatch.delenv("FLASHCLI_RUNTIME_CUDA_TAG", raising=False)
    assert env_key_is_cuda("shared-cpu") is False
    assert bundle_torch_index(bundle) == "cpu"  # type: ignore[arg-type]
    assert resolve_artifact_cuda_tag(bundle) == ""  # type: ignore[arg-type]


def test_parseable_symbolic_cuda_key_still_uses_host_injected_tag(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    bundle = _bundle()
    for key in ("shared-nvidia-linux-x86_64", "nvidia-sm120-cu130"):
        bundle.raw["runtime"][key] = "runtime/shared"
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "shared-nvidia-linux-x86_64")
    monkeypatch.setenv("FLASHCLI_RUNTIME_CUDA_TAG", "130")
    assert runtime_cuda_tag("shared-nvidia-linux-x86_64") == "130"
    assert env_key_is_cuda("shared-nvidia-linux-x86_64") is True
    assert bundle_torch_index(bundle) == "cu128"  # type: ignore[arg-type]
    assert resolve_artifact_cuda_tag(bundle) == "130"  # type: ignore[arg-type]


@pytest.mark.parametrize(
    ("tag", "want"),
    [("124", "cu124"), ("128", "cu128"), ("130", "cu128"), ("131", "cu128")],
)
def test_cuda_tag_torch_index_mapping_matches_go(tag: str, want: str) -> None:
    assert torch_index_for_cuda_tag(tag) == want


def test_runtime_detect_exposes_no_host_gpu_probe() -> None:
    for name in (
        "detect_gpu",
        "detect_gpu_or_raise",
        "detect_cuda_tag_from_nvidia_smi",
        "detect_cuda_tag_from_nvcc",
    ):
        assert not hasattr(detect, name)
