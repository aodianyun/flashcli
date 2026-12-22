"""Build-script bootstrap: no installed flashcli required."""

from __future__ import annotations

import json
import subprocess
import sys

from support.paths import ROOT

_SCRIPTS_LIB = ROOT / "scripts" / "lib"
if str(_SCRIPTS_LIB) not in sys.path:
    sys.path.insert(0, str(_SCRIPTS_LIB))

from flashcli_bundle_path import ensure_flashcli_bundle_on_path  # noqa: E402


def test_generate_runtime_manifest_imports_without_flashcli_package() -> None:
    ensure_flashcli_bundle_on_path(ROOT)
    from flashcli_bundle.native_naming import (  # noqa: F401
        parse_native_tag_from_filename,
    )

    parsed = parse_native_tag_from_filename(
        "flash_rt_qwen3_vl_kernels-dev-sm120-cu130-linux-x86_64-py312.so"
    )
    assert parsed is not None
    assert parsed.catalog_key() == "sm120-cu130-linux-x86_64-py312"

    win = parse_native_tag_from_filename(
        "flash_rt_kernels-dev-sm120-cu130-windows-x86_64-py312.pyd"
    )
    assert win is not None
    assert win.catalog_key() == "sm120-cu130-windows-x86_64-py312"


def test_generate_runtime_manifest_scans_pyd_cells(tmp_path) -> None:
    lib = tmp_path / "lib"
    lib.mkdir()
    (lib / "flash_rt_kernels-dev-sm120-cu130-windows-x86_64-py312.pyd").write_bytes(b"MZ")
    bundle_json = tmp_path / "flashcli-bundle.json"
    bundle_json.write_text(
        json.dumps(
            {
                "format": "flashcli-model-bundle",
                "format_version": 3,
                "protocol_version": 1,
                "name": "demo",
                "python_abi": "312",
            }
        ),
        encoding="utf-8",
    )
    out = tmp_path / "overlay.json"
    proc = subprocess.run(
        [
            sys.executable,
            str(ROOT / "scripts" / "generate_runtime_manifest.py"),
            "--bundle-json",
            str(bundle_json),
            "--lib-dir",
            str(lib),
            "--runtime-version",
            "test",
            "--flashrt-tag",
            "dev",
            "--git-commit",
            "0" * 40,
            "--build-id",
            "test",
            "--sm",
            "120",
            "--os-name",
            "windows",
            "--cpuarch",
            "x86_64",
            "--gpu-arch",
            "120",
            "--cuda-tag",
            "130",
            "--toolkit",
            "13.0",
            "--torch-index",
            "cu128",
            "--min-driver",
            "550.54.14",
            "--has-fa2",
            "0",
            "--has-fp4",
            "0",
            "--has-fmha",
            "0",
            "--python-minor",
            "312",
            "--matrix-manifest",
            "--output-json",
            str(out),
        ],
        cwd=ROOT,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=60,
    )
    assert proc.returncode == 0, proc.stderr
    payload = json.loads(out.read_text(encoding="utf-8"))
    assert payload["runtime"] == {
        "sm120-cu130-windows-x86_64-py312": "runtime/sm120-cu130-windows-x86_64-py312"
    }
    assert payload["build"]["target"]["os"] == "windows"
