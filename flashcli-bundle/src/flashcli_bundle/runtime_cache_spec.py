"""Validation for the minimal manifest ``runtime_cache`` block."""

from __future__ import annotations

import copy
from typing import Any

from flashcli_bundle.manifest import BundleManifest


def _merge(base: Any, overlay: Any) -> Any:
    if not isinstance(base, dict) or not isinstance(overlay, dict):
        return copy.deepcopy(overlay)
    out = copy.deepcopy(base)
    for key, value in overlay.items():
        if key in out:
            out[key] = _merge(out[key], value)
        else:
            out[key] = copy.deepcopy(value)
    return out


def _validate_block(raw: dict[str, Any], prefix: str, version: int) -> list[str]:
    if "runtime_cache" not in raw:
        return []
    if version < 4:
        return [prefix + "runtime_cache requires format_version 4"]
    block = raw.get("runtime_cache")
    if not isinstance(block, dict):
        return [prefix + "runtime_cache must be an object"]
    errors: list[str] = []
    for key in sorted(block):
        if key != "capacity_bytes":
            errors.append(
                prefix
                + f"runtime_cache.{key} is not supported; only "
                "runtime_cache.capacity_bytes is allowed"
            )
    if "capacity_bytes" not in block:
        errors.append(prefix + "runtime_cache.capacity_bytes is required")
        return errors
    value: Any = block.get("capacity_bytes")
    if isinstance(value, bool) or not isinstance(value, int) or value <= 0:
        errors.append(
            prefix + "runtime_cache.capacity_bytes must be a positive integer"
        )
    return errors


def validate_runtime_cache_spec(bundle: BundleManifest) -> list[str]:
    raw = bundle.raw
    try:
        version = int(raw.get("format_version", 3))
    except (TypeError, ValueError):
        version = 3
    if version < 4:
        return _validate_block(raw, "", version)
    base = getattr(bundle, "raw_base", None)
    environments = getattr(bundle, "raw_environments", None)
    if isinstance(base, dict) and isinstance(environments, dict) and environments:
        errors: list[str] = []
        for key in sorted(environments):
            overlay = environments[key]
            if not isinstance(overlay, dict):
                continue
            merged = _merge(base, overlay)
            errors.extend(
                _validate_block(merged, f"environments.{key}: ", version)
            )
        return errors
    return _validate_block(raw, "", version)
