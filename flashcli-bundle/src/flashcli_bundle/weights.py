"""Resolve model weights declared in a model bundle (protocol; resolve only)."""

from __future__ import annotations

import hashlib
import json
import re
from pathlib import Path
from typing import Any

from flashcli_bundle import paths as config
from flashcli_bundle.bundle_config import bundle_dict, bundle_list
from flashcli_bundle.checkpoint import (
    extra_weights_ready,
    has_cached_weight_files,
    has_checkpoint_weight_files,
    has_usable_checkpoint,
    weights_require_norm_stats,
)
from flashcli_bundle.manifest import BundleManifest
from flashcli_bundle.preset import Preset
from flashcli_bundle.preset_ref import preset_cache_key
from flashcli_bundle.variants import (
    bundle_weights_rel,
    has_bundle_variants,
    resolve_bundle_variant,
    variant_extra_weights,
    variant_weights_dir,
    variant_weights_spec,
)

_SKIP_WEIGHT_NAMES = frozenset({".flashcli_model.json", ".gitkeep"})
_STORE_SAFE_RE = re.compile(r"[^A-Za-z0-9._+-]+")


def _store_key_for_spec(spec: dict[str, Any], bundle_name: str) -> str:
    source = str(spec.get("source", "huggingface")).strip().lower() or "huggingface"
    repo = str(spec.get("repo", "")).strip().strip("/") or bundle_name
    revision = str(spec.get("revision", "")).strip() or "main"
    readable_repo = _STORE_SAFE_RE.sub("_", repo.replace("/", "__"))
    readable_rev = _STORE_SAFE_RE.sub("_", revision)
    digest = hashlib.sha256(
        "\x00".join([source, repo, revision]).encode()
    ).hexdigest()[:8]
    return f"store/{source}/{readable_repo}@{readable_rev}-{digest}"


def weights_store_keys(bundle: BundleManifest) -> list[str]:
    """All v4 source-specific store keys (primary + optional alternate)."""
    try:
        version = int(bundle.raw.get("format_version", 3))
    except (TypeError, ValueError):
        version = 3
    if version < 4:
        return []
    spec = weights_spec(bundle)
    keys = [_store_key_for_spec(spec, bundle.name)]
    alt = spec.get("alternates")
    if isinstance(alt, dict):
        # Alternate fields are independent of the primary; an omitted revision
        # defaults to "main" (same as a standalone primary spec), matching Go.
        alt_spec = {
            "source": alt.get("source", ""),
            "repo": alt.get("repo", ""),
            "revision": alt.get("revision", ""),
        }
        key = _store_key_for_spec(alt_spec, bundle.name)
        if key not in keys:
            keys.append(key)
    return keys


def weights_store_key(bundle: BundleManifest) -> str:
    """Primary v4 readable weights-store key; v3 keeps preset cache key."""
    keys = weights_store_keys(bundle)
    return keys[0] if keys else ""

_HOST_PULL_MSG = (
    "Weight download is only supported on the host flashcli CLI. "
    "Run: flashcli pull {ref}"
)


def bundle_weights_dir(
    bundle: BundleManifest,
    *,
    variant: str | None = None,
) -> Path:
    return (bundle.bundle_root / bundle_weights_rel(bundle, variant)).resolve()


def _allow_patterns_from_spec(weights_spec: dict[str, Any] | None) -> list[str] | None:
    if not weights_spec:
        return None
    raw = weights_spec.get("allow_patterns")
    if isinstance(raw, list) and raw:
        return [str(p) for p in raw]
    return None


def has_local_weights(
    path: Path,
    *,
    weights_spec: dict[str, Any] | None = None,
) -> bool:
    if not path.is_dir():
        return False
    require_ns = weights_require_norm_stats(weights_spec)
    patterns = _allow_patterns_from_spec(weights_spec)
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


def extra_weights_spec(
    bundle: BundleManifest,
    *,
    variant: str | None = None,
) -> dict[str, Any]:
    if has_bundle_variants(bundle):
        key = resolve_bundle_variant(bundle, variant)
        return variant_extra_weights(bundle, key)
    extra = bundle_dict(bundle, "extra_weights")
    if extra:
        return extra
    return {}


def post_pull_steps(bundle: BundleManifest) -> list[Any]:
    return bundle_list(bundle, "post_pull")


def apply_bundle_env(
    bundle: BundleManifest,
    *,
    variant: str | None = None,
) -> None:
    """Write manifest ``env`` into the process (engine entry only; see ``entry_env``)."""
    import os

    if has_bundle_variants(bundle):
        from flashcli_bundle.variants import variant_env

        key = resolve_bundle_variant(bundle, variant)
        merged = variant_env(bundle, key)
    else:
        merged = bundle_dict(bundle, "env")
    for key, value in merged.items():
        if isinstance(value, str):
            os.environ[key] = value.format(
                models_dir=str(config.MODELS_DIR),
                bundle_root=str(bundle.bundle_root.resolve()),
                cache_dir=os.environ.get("FLASHCLI_CACHE_DIR", ""),
            )


def _weights_missing_error(preset: Preset) -> FileNotFoundError:
    return FileNotFoundError(
        f"Model weights for preset {preset.name!r} are not available "
        "(no bundle-local checkpoint and nothing in the flashcli cache).\n"
        f"Run on the host CLI: flashcli pull {preset.name}"
    )


def _extra_weights_missing_error(key: str, dest: Path) -> FileNotFoundError:
    return FileNotFoundError(
        f"Extra weights {key!r} are not cached at {dest}.\n"
        "Run on the host CLI: flashcli pull <preset>"
    )


def extra_weight_dest(
    bundle: BundleManifest | None,
    key: str,
    spec: dict[str, Any],
    *,
    checkpoint_dir: Path | None = None,
) -> Path:
    """Resolved on-disk directory for one ``extra_weights`` entry."""
    weights_dir = str(spec.get("weights_dir", "")).strip().strip("/")
    if weights_dir:
        if checkpoint_dir is None:
            raise ValueError(
                f"extra_weights.{key!r} uses weights_dir but checkpoint_dir "
                "is unknown"
            )
        return checkpoint_dir.expanduser().resolve() / weights_dir
    sub = str(spec.get("checkpoint_subdir", "")).strip().strip("/")
    if sub:
        if checkpoint_dir is None:
            raise ValueError(
                f"extra_weights.{key!r} uses checkpoint_subdir but checkpoint_dir "
                "is unknown"
            )
        return checkpoint_dir.expanduser().resolve() / sub
    if bundle is not None:
        rel = str(spec.get("relative_dir", "")).strip()
        if rel:
            return (bundle.bundle_root / rel).resolve()
    cache_name = str(spec.get("cache_name", key))
    return config.MODELS_DIR / cache_name


def extra_weight_dir(
    bundle: BundleManifest,
    key: str,
    spec: dict[str, Any],
    *,
    checkpoint_dir: Path | None = None,
) -> Path:
    """Resolved on-disk directory for one ``extra_weights`` entry."""
    return extra_weight_dest(bundle, key, spec, checkpoint_dir=checkpoint_dir)


def require_extra_weights_cached(
    bundle: BundleManifest | None,
    *,
    variant: str | None = None,
    checkpoint_dir: Path | None = None,
) -> None:
    """Raise if manifest extra_weights are not present (no download)."""
    if bundle is None:
        return
    extra = extra_weights_spec(bundle, variant=variant)
    for key, spec in extra.items():
        if not isinstance(spec, dict):
            continue
        source = str(spec.get("source", "huggingface")).lower()
        if source != "bundled" and not str(spec.get("repo", "")).strip():
            continue
        dest = extra_weight_dest(bundle, key, spec, checkpoint_dir=checkpoint_dir)
        from flashcli_bundle.checkpoint import extra_weights_ready

        require_ns = weights_require_norm_stats(spec)
        if extra_weights_ready(dest, spec):
            continue
        raise _extra_weights_missing_error(key, dest)


def resolve_checkpoint(
    preset: Preset,
    bundle: BundleManifest | None = None,
    *,
    checkpoint_override: Path | None = None,
    variant: str | None = None,
) -> Path | None:
    if checkpoint_override is not None:
        path = checkpoint_override.expanduser().resolve()
        return path if path.exists() else None
    spec = weights_spec(bundle, variant=variant) if bundle is not None else {}
    if bundle is not None:
        local = bundle_weights_dir(bundle, variant=variant)
        if has_local_weights(local, weights_spec=spec):
            return local
    # Cache base is variant-independent (``models/<name>/<version>``); the
    # checkpoint lives under the variant's ``weights_dir`` (see
    # docs/bundle_publish_standard.md §4.4.1).  A v4 bundle with an alternate
    # may have downloaded its weights from either hub, so check every declared
    # source-specific store key (primary first, then alternate).
    rel = bundle_weights_rel(bundle, variant) if bundle is not None else "checkpoint"
    if bundle is not None:
        keys = weights_store_keys(bundle)
        if keys:
            for key in keys:
                found = _checkpoint_at(config.MODELS_DIR / key / rel, spec)
                if found is not None:
                    return found
            return None
        base = config.MODELS_DIR / preset_cache_key(preset)
    else:
        base = config.MODELS_DIR / preset_cache_key(preset)
    return _checkpoint_at(base / rel, spec)


def _checkpoint_at(cache: Path, spec: dict[str, Any]) -> Path | None:
    """Resolve a checkpoint from a concrete weights dir (marker then weights)."""
    marker = cache / ".flashcli_model.json"
    if marker.is_file():
        try:
            data = json.loads(marker.read_text(encoding="utf-8"))
            ckpt = Path(str(data.get("checkpoint", ""))).expanduser()
            if ckpt.is_dir() and has_local_weights(ckpt, weights_spec=spec):
                return ckpt.resolve()
        except json.JSONDecodeError:
            pass
    if has_local_weights(cache, weights_spec=spec):
        return cache.resolve()
    return None


def ensure_checkpoint(
    preset: Preset,
    bundle: BundleManifest | None = None,
    *,
    checkpoint_override: Path | None = None,
    variant: str | None = None,
    quiet: bool = False,
    download: bool = True,
) -> Path:
    """Resolve checkpoint without downloading (raises if missing and *download* is False)."""
    if checkpoint_override is not None:
        path = checkpoint_override.expanduser().resolve()
        if not path.exists():
            raise FileNotFoundError(f"Checkpoint not found: {path}")
        return path

    if bundle is None:
        raise ValueError(
            f"No bundle for preset {preset.name!r}; weights must come from "
            "flashcli-bundle.json via a resolved model bundle."
        )

    spec = weights_spec(bundle, variant=variant)
    local = bundle_weights_dir(bundle, variant=variant)
    if has_local_weights(local, weights_spec=spec):
        if not quiet:
            print(f"Using bundle-local weights: {local}")
        require_extra_weights_cached(
            bundle, variant=variant, checkpoint_dir=local
        )
        return local

    existing = resolve_checkpoint(preset, bundle=bundle, variant=variant)
    if existing is not None:
        if not quiet:
            print(f"Using cached weights: {existing}")
        require_extra_weights_cached(
            bundle, variant=variant, checkpoint_dir=existing
        )
        return existing

    if not download:
        raise _weights_missing_error(preset)
    raise RuntimeError(_HOST_PULL_MSG.format(ref=preset.name))
