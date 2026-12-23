"""Catalog / runtime environment keys: platform tail, os, arch, Python ABI."""

from __future__ import annotations

import os
import re
import sys
from dataclasses import dataclass

_PY_SUFFIX_RE = re.compile(r"^py(3\d{2})$")


def _parse_nvidia_segments(platform_tail: str) -> tuple[str | None, str | None]:
    sm: str | None = None
    cuda: str | None = None
    for part in platform_tail.split("-"):
        if part.startswith("sm") and len(part) > 2 and sm is None:
            sm = part[2:]
        elif part.startswith("cu") and len(part) > 2 and cuda is None:
            cuda = part[2:]
    return sm, cuda


@dataclass(frozen=True)
class RuntimeEnvKey:
    platform_tail: str
    os_name: str
    arch: str
    python_minor: str | None = None
    sm: str | None = None
    cuda_tag: str | None = None

    def catalog_name(self) -> str:
        base = f"{self.platform_tail}-{self.os_name}-{self.arch}"
        if self.python_minor:
            return f"{base}-py{self.python_minor}"
        return base


def host_python_minor() -> str:
    """Two-digit minor for catalog keys: 3.10 -> '310', 3.12 -> '312'."""
    return f"{sys.version_info.major}{sys.version_info.minor:02d}"


def parse_variant_key(name: str) -> RuntimeEnvKey:
    """Parse env keys with fixed tail ``…-{os}-{arch}-py{NNN}``."""
    parts = [p for p in name.strip().split("-") if p]
    python_minor: str | None = None
    if parts and _PY_SUFFIX_RE.match(parts[-1]):
        python_minor = parts[-1][2:]
        parts = parts[:-1]

    if len(parts) < 3:
        raise ValueError(f"invalid catalog environment key: {name!r}")

    arch = parts[-1]
    os_name = parts[-2]
    platform_tail = "-".join(parts[:-2])
    if not platform_tail:
        raise ValueError(f"invalid catalog environment key: {name!r}")

    sm, cuda = _parse_nvidia_segments(platform_tail)
    return RuntimeEnvKey(
        platform_tail=platform_tail,
        os_name=os_name,
        arch=arch,
        python_minor=python_minor,
        sm=sm,
        cuda_tag=cuda,
    )


def key_has_python_tag(name: str) -> bool:
    return bool(re.search(r"-py3\d{2}$", name.strip()))


def runtime_cuda_tag(env_key: str | None = None) -> str:
    """CUDA tag for the host-selected cell.

    The Go host injects FLASHCLI_RUNTIME_CUDA_TAG for every selected CUDA
    cell, including symbolic fallback names and keys whose tag cannot be parsed
    from the name. That value is authoritative when present. Direct callers
    without it may still pass a canonical CUDA key (``sm...-cu130-...``); other
    keys carry no CUDA tag. No GPU probe happens here.
    """
    key = (env_key or os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "")).strip()
    injected = os.environ.get("FLASHCLI_RUNTIME_CUDA_TAG", "").strip()
    if injected:
        return injected.lstrip("cuCU")
    if key:
        try:
            return parse_variant_key(key).cuda_tag or ""
        except ValueError:
            pass
    return ""


def env_key_is_cuda(name: str) -> bool:
    """True only for CUDA cells, including symbolic cells with a host tag."""
    return bool(runtime_cuda_tag(name))


def cuda_runtime_family(cuda_tag: str) -> str:
    """Group CUDA tags for fuzzy catalog match (12.x vs 13.x runtime)."""
    tag = cuda_tag.strip()
    if tag.startswith("13") or tag in ("130",):
        return "13"
    if tag.startswith("12") or tag in ("124", "128", "120"):
        return "12"
    return tag[:2] if len(tag) >= 2 else tag
