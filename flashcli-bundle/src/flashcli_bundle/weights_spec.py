"""Weights manifest validation (shared by host sync and bundle layout checks)."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from flashcli_bundle.bundle_config import bundle_dict
from flashcli_bundle.checkpoint import (
    extra_weights_ready,
    has_cached_weight_files,
    has_checkpoint_weight_files,
    has_usable_checkpoint,
    weights_require_norm_stats,
)
from flashcli_bundle.manifest import BundleManifest
from flashcli_bundle.variants import (
    bundle_variants,
    has_bundle_variants,
    resolve_bundle_variant,
    variant_weights_dir,
    variant_weights_spec,
)

_SKIP_WEIGHT_NAMES = frozenset({".flashcli_model.json", ".gitkeep"})


def bundle_weights_dir(
    bundle: BundleManifest,
    *,
    variant: str | None = None,
) -> Path:
    if has_bundle_variants(bundle):
        key = resolve_bundle_variant(bundle, variant)
        rel = variant_weights_dir(bundle, key)
    else:
        rel = str(bundle.raw.get("weights_dir", "checkpoint")).strip() or "checkpoint"
    return (bundle.bundle_root / rel).resolve()


def has_local_weights(
    path: Path,
    *,
    weights_spec: dict[str, Any] | None = None,
) -> bool:
    if not path.is_dir():
        return False
    require_ns = weights_require_norm_stats(weights_spec)
    patterns: list[str] | None = None
    if weights_spec is not None:
        raw = weights_spec.get("allow_patterns")
        if isinstance(raw, list) and raw:
            patterns = [str(p) for p in raw]
    if patterns is not None:
        if has_cached_weight_files(
            path, patterns, require_norm_stats=require_ns
        ):
            return True
        for entry in path.iterdir():
            if entry.name in _SKIP_WEIGHT_NAMES or entry.name.startswith("."):
                continue
            if entry.name == ".cache" or not entry.is_dir():
                continue
            if has_cached_weight_files(
                entry, patterns, require_norm_stats=require_ns
            ):
                return True
        return False
    if has_usable_checkpoint(path, require_norm_stats=require_ns):
        return True
    if weights_spec is not None and extra_weights_ready(path, weights_spec):
        return True
    if require_ns and has_checkpoint_weight_files(path):
        return False
    for entry in path.iterdir():
        if entry.name in _SKIP_WEIGHT_NAMES or entry.name.startswith("."):
            continue
        if entry.name == ".cache":
            continue
        if not entry.is_dir():
            continue
        if has_usable_checkpoint(entry, require_norm_stats=require_ns):
            return True
        if weights_spec is not None and extra_weights_ready(entry, weights_spec):
            return True
    return False


def weights_spec(
    bundle: BundleManifest,
    *,
    variant: str | None = None,
) -> dict[str, Any]:
    if has_bundle_variants(bundle):
        key = resolve_bundle_variant(bundle, variant)
        return variant_weights_spec(bundle, key)
    return bundle_dict(bundle, "weights")


def _format_version(bundle: BundleManifest) -> int:
    try:
        return int(bundle.raw.get("format_version", 3))
    except (TypeError, ValueError):
        return 3


def _validate_alternates(
    block: dict[str, Any], prefix: str, format_version: int
) -> list[str]:
    if "alternates" not in block:
        return []
    if format_version < 4:
        return [f"{prefix}alternates requires format_version 4"]
    alt = block.get("alternates")
    if not isinstance(alt, dict):
        return [f"{prefix}alternates must be a single object (not an array)"]
    primary = str(block.get("source", "huggingface")).strip().lower() or "huggingface"
    if primary not in ("huggingface", "modelscope"):
        return [
            f"{prefix}alternates requires source to be huggingface or modelscope, "
            f"got {primary!r}"
        ]
    errors: list[str] = []
    alt_source = str(alt.get("source", "")).strip().lower()
    if alt_source in ("huggingface", "modelscope"):
        if alt_source == primary:
            errors.append(
                f"{prefix}alternates.source must differ from the primary source ({primary})"
            )
    elif not alt_source:
        errors.append(
            f"{prefix}alternates.source is required (huggingface or modelscope)"
        )
    else:
        errors.append(f"{prefix}unsupported alternates.source: {alt_source!r}")
    if not str(alt.get("repo", "")).strip():
        errors.append(f"{prefix}alternates.repo is required")
    return errors


def _validate_block(
    block: dict[str, Any], prefix: str, format_version: int
) -> list[str]:
    errors: list[str] = []
    source = str(block.get("source", "huggingface")).strip().lower() or "huggingface"
    if source in ("huggingface", "modelscope"):
        if not str(block.get("repo", "")).strip():
            errors.append(f"{prefix}repo is required when source is {source}")
    elif source == "url":
        if not str(block.get("url", "")).strip():
            errors.append(f"{prefix}url is required when source is url")
    elif source == "bundled":
        if prefix == "weights.":
            errors.append(f"unsupported weights.source: {source!r}")
    else:
        if prefix == "weights.":
            errors.append(f"unsupported weights.source: {source!r}")
        else:
            errors.append(f"{prefix}unsupported source: {source!r}")
    errors.extend(_validate_alternates(block, prefix, format_version))
    return errors


def validate_weights_spec(bundle: BundleManifest) -> list[str]:
    """Validate weights section of flashcli-bundle.json."""
    errors: list[str] = []
    format_version = _format_version(bundle)
    if has_bundle_variants(bundle):
        for name in sorted(bundle_variants(bundle)):
            spec = variant_weights_spec(bundle, name)
            local = bundle_weights_dir(bundle, variant=name)
            if has_local_weights(local, weights_spec=spec):
                continue
            if not spec:
                errors.append(
                    f"variants.{name}: no local {local.name}/ and no weights spec"
                )
                continue
            source = str(spec.get("source", "huggingface")).lower()
            if source in ("huggingface", "modelscope") and not str(
                spec.get("repo", "")
            ).strip():
                errors.append(f"variants.{name}.weights.repo is required")
            errors.extend(
                _validate_alternates(
                    spec, f"variants.{name}.weights.", format_version
                )
            )
        return errors

    spec = weights_spec(bundle)
    local = bundle_weights_dir(bundle)
    if has_local_weights(local, weights_spec=spec):
        return errors

    weights = bundle.raw.get("weights")
    if not isinstance(weights, dict) or not weights:
        errors.append(
            "weights: no local checkpoint/ (or weights/) and no weights download "
            "spec in flashcli-bundle.json — add weights.repo or ship weights in the bundle"
        )
        return errors

    errors.extend(_validate_block(weights, "weights.", format_version))
    for section in ("extra_weights", "extra_pull"):
        blocks = bundle.raw.get(section)
        if not isinstance(blocks, dict):
            continue
        for key in sorted(blocks):
            block = blocks.get(key)
            if isinstance(block, dict):
                errors.extend(
                    _validate_block(block, f"{section}.{key}.", format_version)
                )
    return errors
