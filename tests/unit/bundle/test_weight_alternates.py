"""Tests for manifest `alternates` (single complementary hub object)."""

from __future__ import annotations

from pathlib import Path

from flashcli_bundle import paths as flashcli_paths
from flashcli_bundle.manifest import load_bundle_manifest_data
from flashcli_bundle.preset import Preset
from flashcli_bundle.weights import (
    resolve_checkpoint,
    weights_store_key,
    weights_store_keys,
)
from flashcli_bundle.weights_spec import validate_weights_spec


def _v4(weights: dict, *, extra_weights: dict | None = None) -> dict:
    defaults: dict = {
        "entry": {"run": {"module": "run", "attr": "RunEngine"}},
        "python_abi": "312",
        "python_dependencies": {"pip": ["numpy"]},
        "weights": weights,
    }
    if extra_weights is not None:
        defaults["extra_weights"] = extra_weights
    return {
        "format": "flashcli-model-bundle",
        "format_version": 4,
        "protocol_version": 1,
        "name": "demo",
        "defaults": defaults,
        "environments": {
            "linux": {"runtime": "runtime/linux"},
        },
    }


def _weights(primary: str, alternate: dict | None = None) -> dict:
    spec: dict = {
        "source": primary,
        "repo": "org/model",
        "revision": "1111111111111111111111111111111111111111",
    }
    if alternate is not None:
        spec["alternates"] = alternate
    return spec


def _load(tmp_path: Path, data: dict):
    return load_bundle_manifest_data(data, bundle_root=tmp_path)


def test_valid_hf_modelscope_pair(tmp_path: Path) -> None:
    for primary, alt_source in (
        ("huggingface", "modelscope"),
        ("modelscope", "huggingface"),
    ):
        data = _v4(
            _weights(
                primary,
                {
                    "source": alt_source,
                    "repo": "ms/model",
                    "revision": "3333333333333333333333333333333333333333",
                },
            )
        )
        m = _load(tmp_path, data)
        assert validate_weights_spec(m) == []
        keys = weights_store_keys(m)
        assert len(keys) == 2
        assert keys[0] == weights_store_key(m)
        assert keys[0].startswith(f"store/{primary}/")
        assert keys[1].startswith(f"store/{alt_source}/")


def test_alternates_rejects_invalid_shapes(tmp_path: Path) -> None:
    cases = [
        (
            _weights("huggingface", {"source": "modelscope", "repo": "ms/model"}),
            "single object",
        ),
        (
            _weights("huggingface", {"source": "huggingface", "repo": "org/model"}),
            "must differ",
        ),
        (
            _weights("huggingface", {"source": "modelscope"}),
            "alternates.repo is required",
        ),
        (
            _weights("huggingface", {"repo": "ms/model"}),
            "alternates.source is required",
        ),
    ]
    # First case as a real array, not a dict.
    array_data = _v4(_weights("huggingface"))
    array_data["defaults"]["weights"]["alternates"] = [
        {"source": "modelscope", "repo": "ms/model"}
    ]
    m = _load(tmp_path, array_data)
    errs = validate_weights_spec(m)
    assert any("single object" in e for e in errs), errs

    for spec, needle in cases[1:]:
        m = _load(tmp_path, _v4(spec))
        errs = validate_weights_spec(m)
        assert any(needle in e for e in errs), (spec, errs)


def test_alternates_rejected_on_v3(tmp_path: Path) -> None:
    data = {
        "format": "flashcli-model-bundle",
        "format_version": 3,
        "protocol_version": 1,
        "name": "demo",
        "weights": _weights(
            "huggingface", {"source": "modelscope", "repo": "ms/model"}
        ),
    }
    m = _load(tmp_path, data)
    errs = validate_weights_spec(m)
    assert any("requires format_version 4" in e for e in errs), errs


def test_alternates_validate_extras(tmp_path: Path) -> None:
    data = _v4(
        _weights("huggingface"),
        extra_weights={
            "tokenizer": {
                "source": "huggingface",
                "repo": "org/tok",
                "alternates": {
                    "source": "huggingface",
                    "repo": "org/tok-ms",
                },
            }
        },
    )
    m = _load(tmp_path, data)
    errs = validate_weights_spec(m)
    assert any("extra_weights.tokenizer.alternates.source must differ" in e for e in errs), errs


def test_alternate_default_revision_matches_go_key(tmp_path: Path) -> None:
    data = _v4(
        _weights(
            "huggingface",
            {"source": "modelscope", "repo": "ms/model"},
        )
    )
    m = _load(tmp_path, data)
    keys = weights_store_keys(m)
    assert keys[1] == "store/modelscope/ms__model@main-71cf9cbe", keys


def test_primary_bundled_source_rejected(tmp_path: Path) -> None:
    spec = _weights("huggingface")
    spec["source"] = "bundled"
    spec["relative_dir"] = "weights"
    m = _load(tmp_path, _v4(spec))
    errs = validate_weights_spec(m)
    assert any("unsupported weights.source: 'bundled'" in e for e in errs), errs


def test_resolve_checkpoint_finds_alternate_cache(
    tmp_path: Path, monkeypatch
) -> None:
    monkeypatch.setattr(flashcli_paths, "MODELS_DIR", tmp_path / "models")
    data = _v4(
        _weights(
            "huggingface",
            {
                "source": "modelscope",
                "repo": "ms/model",
                "revision": "3333333333333333333333333333333333333333",
            },
        )
    )
    m = _load(tmp_path, data)
    keys = weights_store_keys(m)
    alt_dir = tmp_path / "models" / Path(keys[1])
    alt_dir.mkdir(parents=True)
    (alt_dir / "config.json").write_text("{}", encoding="utf-8")
    (alt_dir / "model.safetensors").write_text("weights", encoding="utf-8")
    preset = Preset(name="demo", raw={})
    found = resolve_checkpoint(preset, bundle=m)
    assert found == alt_dir.resolve()
