"""Conformance suite for the language-agnostic bundle execution ABI.

Pins docs/bundle_execution_abi.md. Every host implementation (Python today,
Go during the migration) must satisfy this same matrix so the two hosts cannot
drift. The python fixture is validated structurally; the native fixtures carry
portable reference stubs that exercise the wire protocol / factory symbol.
The POSIX executable fixture round trip lives in test_execution_abi_posix.py.
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from flashcli_bundle.manifest import (
    load_bundle_manifest_data,
    validate_bundle_execution,
)

FIXTURES = Path(__file__).resolve().parent / "fixtures"

_MANIFEST_CASES = [
    ("python_echo", "run", "python"),
    ("exec_echo", "run", "native-exec"),
    ("abi_echo", "run", "native-abi"),
]


def _load(fixture: str):
    root = FIXTURES / fixture
    data = json.loads((root / "flashcli-bundle.json").read_text(encoding="utf-8"))
    return load_bundle_manifest_data(data, bundle_root=root)


@pytest.mark.parametrize("fixture,capability,kind", _MANIFEST_CASES)
def test_fixture_kind_resolves(fixture: str, capability: str, kind: str) -> None:
    manifest = _load(fixture)
    spec = manifest.entry_run if capability == "run" else manifest.entry_serve
    assert spec is not None
    assert spec.kind == kind
    assert manifest.supports(capability)
    assert validate_bundle_execution(manifest) == []


def test_python_fixture_entry_fields() -> None:
    manifest = _load("python_echo")
    assert manifest.entry_run.module == "run"
    assert manifest.entry_run.attr == "RunEngine"
    assert manifest.entry_run.native == {}


def test_exec_fixture_command_and_transport() -> None:
    manifest = _load("exec_echo")
    assert manifest.entry_run.native["command"] == ["bin/exec_echo"]
    assert manifest.entry_run.native["transport"] == "stdio"


def test_abi_fixture_library() -> None:
    manifest = _load("abi_echo")
    assert manifest.entry_run.native["library"].endswith("libabi_echo.so")
    assert manifest.entry_run.native["open_symbol"] == "frt_model_runtime_open_v1"


# --- negative matrix: every host must fail closed -------------------------


def _manifest(entry: dict, extra: dict | None = None) -> dict:
    data = {
        "format": "flashcli-model-bundle",
        "format_version": 3,
        "protocol_version": 1,
        "name": "t",
        "python_abi": "310",
        "entry": entry,
        "runtime": {"sm89-cu124-linux-x86_64-py310": "runtime/x"},
    }
    if extra:
        data.update(extra)
    return data


def test_unknown_kind_is_rejected() -> None:
    manifest = load_bundle_manifest_data(
        _manifest({"run": {"kind": "wasm"}}), bundle_root=Path("/tmp")
    )
    errors = validate_bundle_execution(manifest)
    assert any("kind" in e for e in errors)


def test_native_exec_requires_version() -> None:
    with pytest.raises(ValueError, match="exec_protocol_version"):
        load_bundle_manifest_data(
            _manifest({"run": {"kind": "native-exec", "native": {"command": ["x"]}}}),
            bundle_root=Path("/tmp"),
        )


def test_native_exec_missing_command_is_invalid() -> None:
    manifest = load_bundle_manifest_data(
        _manifest(
            {"run": {"kind": "native-exec", "native": {}}},
            {"exec_protocol_version": 1},
        ),
        bundle_root=Path("/tmp"),
    )
    assert any("command" in e for e in validate_bundle_execution(manifest))


def test_native_abi_requires_version() -> None:
    with pytest.raises(ValueError, match="runtime_abi_version"):
        load_bundle_manifest_data(
            _manifest(
                {"run": {"kind": "native-abi", "native": {"library": "lib.so"}}}
            ),
            bundle_root=Path("/tmp"),
        )


def test_stray_native_version_is_rejected() -> None:
    with pytest.raises(ValueError, match="no native-exec entry"):
        load_bundle_manifest_data(
            _manifest({"run": {"module": "run", "attr": "RunEngine"}},
                      {"exec_protocol_version": 1}),
            bundle_root=Path("/tmp"),
        )
