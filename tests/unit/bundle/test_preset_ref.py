"""Local bundle preset-ref identity and Windows path parsing."""

from __future__ import annotations

import hashlib
import re
from pathlib import Path

from flashcli_bundle.preset_ref import (
    local_bundle_id,
    parse_bundle_path_arg,
    resolve_local_bundle_preset,
)


def _manifest(root: Path, name: str) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    (root / "flashcli-bundle.json").write_text(
        '{"format":"flashcli-model-bundle","format_version":4,'
        '"protocol_version":1,"name":' + repr(name).replace("'", '"') + "}",
        encoding="utf-8",
    )
    return root


def test_local_bundle_id_matches_canonical_path_algorithm(tmp_path: Path) -> None:
    root = _manifest(tmp_path / "checkout", "Demo Bundle/v1")
    resolved = root.expanduser().resolve()
    digest = hashlib.sha256(str(resolved).encode()).hexdigest()[:12]
    want = f"{re.sub(r'[^A-Za-z0-9._+-]+', '-', 'Demo Bundle/v1').strip('-')}-local-{digest}"
    assert local_bundle_id(root) == want
    assert local_bundle_id(Path(str(root) + "/.")) == want


def test_local_bundle_id_disambiguates_same_basename(tmp_path: Path) -> None:
    a = _manifest(tmp_path / "a" / "dist", "demo")
    b = _manifest(tmp_path / "b" / "dist", "demo")
    assert local_bundle_id(a) != local_bundle_id(b)


def test_parse_bundle_path_arg_preserves_windows_drive(tmp_path: Path) -> None:
    raw = r"C:\work\bundles\qwen@qwen36"
    body, variant = parse_bundle_path_arg(raw)
    assert body == r"C:\work\bundles\qwen"
    assert variant == "qwen36"


def test_resolve_local_bundle_preset_uses_local_ref(tmp_path: Path) -> None:
    root = _manifest(tmp_path / "bundle", "demo")
    preset = resolve_local_bundle_preset(root, "v1")
    bundle_id = local_bundle_id(root)
    assert preset.name == f"local:{bundle_id}@v1"
    assert preset.raw["bundle"]["local_root"] == str(root.resolve())
    assert preset.raw["bundle_variant"] == "v1"
