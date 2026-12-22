"""Shell-level native naming helpers used by bundle build/pack scripts."""

from __future__ import annotations

import subprocess

from support.paths import ROOT
from support.shell import resolve_bash


def test_windows_aliases_map_to_canonical_env_key_and_pyd() -> None:
    proc = subprocess.run(
        [
            resolve_bash(),
            "-c",
            "set -e; source scripts/lib/native_naming.sh; "
            "native_ext_for_os win; "
            "OS_NAME=win native_ext_for_os; "
            "runtime_env_key 86 130 win x86_64 312; "
            "native_artifact_tag dev 86 130 win x86_64 312",
        ],
        cwd=ROOT,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=True,
    )
    assert proc.stdout.splitlines() == [
        ".pyd",
        ".pyd",
        "sm86-cu130-windows-x86_64-py312",
        "dev-sm86-cu130-windows-x86_64-py312",
    ]
