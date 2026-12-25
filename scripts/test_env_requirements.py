"""Read environment requirements from the existing profile registry."""

from __future__ import annotations

import json
import platform
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
PROFILES_PATH = ROOT / "tests" / "profiles.json"


def host_os() -> str:
    return platform.system().lower()


def load_profiles() -> dict:
    return json.loads(PROFILES_PATH.read_text(encoding="utf-8"))


def _variants(data: dict, name: str, os_name: str, skip_gpu: bool) -> list[dict]:
    profiles = data["profiles"]
    if name not in profiles:
        raise ValueError(f"unknown profile: {name}")
    raw = profiles[name]
    compose = raw.get("compose")
    if compose:
        result: list[dict] = []
        for component in compose:
            result.extend(_variants(data, str(component), os_name, skip_gpu))
        return result
    variant = raw.get("platforms", {}).get(os_name)
    if variant is None:
        available = ", ".join(sorted(raw.get("platforms", {}))) or "none"
        raise ValueError(
            f"profile {name!r} has no {os_name} variant (available: {available})"
        )
    resolved = dict(variant)
    block = resolved.pop("gpu_block", None)
    if block and not skip_gpu:
        resolved["requires"] = list(resolved.get("requires", [])) + list(
            block.get("requires", [])
        )
    resolved["profile"] = name
    return [resolved]


def requirements_for(
    profiles: list[str], *, os_name: str | None = None, skip_gpu: bool = False
) -> tuple[str, list[str], list[dict]]:
    selected_os = os_name or host_os()
    data = load_profiles()
    variants = [
        variant
        for name in profiles
        for variant in _variants(data, name, selected_os, skip_gpu)
    ]
    requirements = list(
        dict.fromkeys(
            requirement
            for variant in variants
            for requirement in variant.get("requires", [])
        )
    )
    return selected_os, requirements, variants
