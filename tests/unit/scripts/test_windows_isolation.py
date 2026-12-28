from __future__ import annotations

from support.windows_isolation import (
    WINDOWS_ISOLATION_DEFAULTS,
    isolated_windows_env,
    windows_powershell_module_path,
)


def test_isolated_windows_env_sets_all_disposable_state() -> None:
    env = isolated_windows_env(
        localappdata="C:/tmp/local",
        home="C:/tmp/home",
        base={"PATH": "x", "FLASHCLI_WINDOWS_FLAVOR_PROBE": "1"},
        extra={"EXTRA": "1"},
    )
    assert env["LOCALAPPDATA"] == "C:/tmp/local"
    assert env["FLASHCLI_HOME"] == "C:/tmp/home"
    assert env["FLASHCLI_WINDOWS_FLAVOR_PROBE"] == "0"
    assert env["NO_PROXY"] == WINDOWS_ISOLATION_DEFAULTS["NO_PROXY"]
    assert env["no_proxy"] == WINDOWS_ISOLATION_DEFAULTS["no_proxy"]
    assert env["PATH"] == "x"
    assert env["EXTRA"] == "1"


def test_windows_powershell_module_path_excludes_powershell_7_modules() -> None:
    env = {
        "USERPROFILE": r"C:\Users\test",
        "ProgramFiles": r"C:\Program Files",
        "SystemRoot": r"C:\Windows",
        "PSModulePath": r"C:\Program Files\PowerShell\Modules",
    }
    assert windows_powershell_module_path(env, separator=";") == ";".join(
        [
            r"C:\Users\test\Documents\WindowsPowerShell\Modules",
            r"C:\Program Files\WindowsPowerShell\Modules",
            r"C:\Windows\System32\WindowsPowerShell\v1.0\Modules",
        ]
    )
