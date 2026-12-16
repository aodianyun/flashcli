"""Tests for the minimal runtime_cache manifest block and Python helper."""

from __future__ import annotations

import os
from pathlib import Path

import pytest

from flashcli_bundle.cache import (
    cache_capacity_bytes,
    cache_dir,
    runtime_cache_capacity_bytes,
    runtime_cache_contains,
    runtime_cache_dir,
    safe_remove_runtime_cache_path,
)
from flashcli_bundle.entry_env import inject_engine_entry_env, inject_script_entry_env
from flashcli_bundle.manifest import load_bundle_manifest_data
from flashcli_bundle.preset import Preset
from flashcli_bundle.runtime_cache_spec import validate_runtime_cache_spec
from flashcli_bundle.weights import apply_bundle_env


def _v4(runtime_cache=None, *, extra_weights=None) -> dict:
    defaults: dict = {
        "entry": {"run": {"module": "run", "attr": "RunEngine"}},
        "python_abi": "312",
        "python_dependencies": {"pip": ["numpy"]},
    }
    if runtime_cache is not None:
        defaults["runtime_cache"] = runtime_cache
    if extra_weights is not None:
        defaults["extra_weights"] = extra_weights
    return {
        "format": "flashcli-model-bundle",
        "format_version": 4,
        "protocol_version": 1,
        "name": "demo",
        "defaults": defaults,
        "environments": {"linux": {"runtime": "runtime/linux"}},
    }


def _load(tmp_path: Path, data: dict):
    return load_bundle_manifest_data(data, bundle_root=tmp_path)


def test_runtime_cache_valid_and_absent(tmp_path: Path) -> None:
    assert validate_runtime_cache_spec(_load(tmp_path, _v4())) == []
    m = _load(tmp_path, _v4({"capacity_bytes": 1024}))
    assert validate_runtime_cache_spec(m) == []


def test_runtime_cache_invalid(tmp_path: Path) -> None:
    cases = [
        (_v4({"capacity_bytes": 0}), "positive integer"),
        (_v4({"capacity_bytes": -5}), "positive integer"),
        (_v4({"capacity_bytes": True}), "positive integer"),
        (_v4({"capacity_bytes": "1024"}), "positive integer"),
        (_v4({"capacity_bytes": 1, "entries": {}}), "is not supported"),
        (_v4({}), "capacity_bytes is required"),
        (_v4([{"capacity_bytes": 1}]), "must be an object"),
    ]
    for data, needle in cases:
        errs = validate_runtime_cache_spec(_load(tmp_path, data))
        assert any(needle in e for e in errs), (data, errs)


def test_runtime_cache_environment_overlay(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    data = _v4({"capacity_bytes": 1024})
    data["environments"]["linux"]["runtime_cache"] = {"capacity_bytes": 2048}
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "linux")
    m = _load(tmp_path, data)
    assert validate_runtime_cache_spec(m) == []
    assert m.raw["runtime_cache"]["capacity_bytes"] == 2048


def test_runtime_cache_validates_all_environment_overlays(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    data = _v4({"capacity_bytes": 1024})
    data["environments"]["other"] = {"runtime": "runtime/other"}
    data["environments"]["linux"]["runtime_cache"] = {"capacity_bytes": 0}
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "other")
    m = _load(tmp_path, data)
    errs = validate_runtime_cache_spec(m)
    assert any(
        "environments.linux" in e and "positive integer" in e for e in errs
    ), errs


def test_runtime_cache_requires_v4(tmp_path: Path) -> None:
    data = {
        "format": "flashcli-model-bundle",
        "format_version": 3,
        "protocol_version": 1,
        "name": "demo",
        "runtime_cache": {"capacity_bytes": 1},
    }
    errs = validate_runtime_cache_spec(_load(tmp_path, data))
    assert any("requires format_version 4" in e for e in errs), errs


def test_runtime_cache_helper(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    monkeypatch.delenv("FLASHCLI_CACHE_DIR", raising=False)
    monkeypatch.delenv("FLASHCLI_CACHE_CAPACITY_BYTES", raising=False)
    assert runtime_cache_dir() is None
    assert cache_dir() is None
    assert runtime_cache_capacity_bytes() is None
    assert cache_capacity_bytes() is None

    root = tmp_path / "derived" / "demo" / "1.0"
    root.mkdir(parents=True)
    monkeypatch.setenv("FLASHCLI_CACHE_DIR", str(root))
    monkeypatch.setenv("FLASHCLI_CACHE_CAPACITY_BYTES", "2048")
    assert runtime_cache_dir() == root.resolve()
    assert cache_dir() == root.resolve()
    assert runtime_cache_capacity_bytes() == 2048
    assert cache_capacity_bytes() == 2048
    assert runtime_cache_contains(root / "a.bin")
    assert not runtime_cache_contains(tmp_path / "other")

    target = root / "sub" / "file.bin"
    target.parent.mkdir()
    target.write_text("x", encoding="utf-8")
    safe_remove_runtime_cache_path(target.parent)
    assert not target.parent.exists()
    with pytest.raises(ValueError):
        safe_remove_runtime_cache_path(tmp_path / "outside")


def test_apply_bundle_env_expands_cache_dir(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    cache = tmp_path / "derived" / "demo" / "1.0"
    monkeypatch.setenv("FLASHCLI_CACHE_DIR", str(cache))
    data = _v4()
    data["defaults"]["env"] = {"MY_CACHE": "{cache_dir}/sub", "MY_ROOT": "{bundle_root}"}
    m = _load(tmp_path, data)
    apply_bundle_env(m)
    assert os.environ["MY_CACHE"] == f"{cache}/sub"
    assert os.environ["MY_ROOT"] == str(tmp_path.resolve())


def test_entry_env_keeps_host_cache_env(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    cache = tmp_path / "derived" / "demo" / "1.0"
    monkeypatch.setenv("FLASHCLI_CACHE_DIR", str(cache))
    monkeypatch.setenv("FLASHCLI_CACHE_CAPACITY_BYTES", "1024")
    data = _v4({"capacity_bytes": 1024})
    data["defaults"]["env"] = {"MY_CACHE": "{cache_dir}/sub"}
    m = _load(tmp_path, data)
    ckpt = tmp_path / "checkpoint"
    ckpt.mkdir()
    inject_script_entry_env(
        preset=Preset(name="demo/demo:1.0.0"),
        bundle=m,
        checkpoint=ckpt,
        variant=None,
    )
    assert os.environ["FLASHCLI_CACHE_DIR"] == str(cache)
    assert os.environ["FLASHCLI_CACHE_CAPACITY_BYTES"] == "1024"
    inject_engine_entry_env(m, variant=None)
    assert os.environ["FLASHCLI_CACHE_DIR"] == str(cache)
    assert os.environ["FLASHCLI_CACHE_CAPACITY_BYTES"] == "1024"
    assert os.environ["MY_CACHE"] == f"{cache}/sub"
