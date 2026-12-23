"""Torch wheel-index helpers for bundle runtime dependencies.

The Go host is the only component that probes the host accelerator and selects
a runtime cell. This module intentionally contains no GPU detection.
"""

from __future__ import annotations

from dataclasses import dataclass


@dataclass(frozen=True)
class GpuInfo:
    """Explicit accelerator metadata accepted by standalone tooling APIs.

    The host/infer runtime never creates this value by probing hardware.
    """

    sm: str
    cuda_tag: str
    os_name: str
    arch: str
    recommended_torch_index: str
    driver_version: str | None = None
    gpu_name: str | None = None


def torch_index_for_cuda_tag(cuda_tag: str) -> str:
    """Map runtime manifest ``cuda_tag`` to PyTorch wheel index name."""
    if cuda_tag.startswith("13") or cuda_tag == "128":
        return "cu128"
    return "cu124"


def torch_index_url(index_name: str) -> str:
    name = index_name if index_name.startswith("cu") else f"cu{index_name}"
    return f"https://download.pytorch.org/whl/{name}"
