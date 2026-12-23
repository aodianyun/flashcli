"""Resolve bundle sources from preset refs."""

from __future__ import annotations

from typing import Any

from flashcli_bundle.preset import Preset

__all__ = [
    "BundleCatalogError",
    "raw_bundle_cfg",
    "repo_url_for_preset",
]


class BundleCatalogError(RuntimeError):
    """Invalid or missing bundle configuration in preset ref."""


def raw_bundle_cfg(preset: Preset) -> dict[str, Any]:
    raw = preset.raw.get("bundle") or {}
    return dict(raw) if isinstance(raw, dict) else {}


def repo_url_for_preset(preset: Preset) -> str:
    raw = raw_bundle_cfg(preset)
    repo = str(raw.get("repo", "")).strip()
    if not repo:
        raise BundleCatalogError(
            f"Preset {preset.name!r} has no bundle.repo. "
            "Use a FlashHub ref such as flashcli-bundle/pi05_libero:1.0.4"
        )
    return repo
