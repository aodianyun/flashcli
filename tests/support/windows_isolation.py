"""Shared environment isolation for Windows tests with disposable state.

Windows E2E tests redirect per-user directories to temp paths. Those tests
must also ignore machine-global FlashServer install records (for example an
existing WSL-flavor flashcli-desktop installer) so results do not depend on
what is installed on the developer/release host.
"""

from __future__ import annotations

import os
import ntpath
from typing import Mapping

WINDOWS_ISOLATION_DEFAULTS = {
    "FLASHCLI_WINDOWS_FLAVOR_PROBE": "0",
    "NO_PROXY": "127.0.0.1,localhost",
    "no_proxy": "127.0.0.1,localhost",
}


def windows_powershell_module_path(env: Mapping[str, str], *, separator: str = os.pathsep) -> str:
    """Return module roots compatible with the inbox Windows PowerShell 5.1."""
    home = env.get("USERPROFILE") or ntpath.expanduser("~")
    program_files = env.get("ProgramFiles") or r"C:\Program Files"
    system_root = env.get("SystemRoot") or env.get("SYSTEMROOT") or r"C:\Windows"
    return separator.join(
        [
            ntpath.join(home, "Documents", "WindowsPowerShell", "Modules"),
            ntpath.join(program_files, "WindowsPowerShell", "Modules"),
            ntpath.join(
                system_root,
                "System32",
                "WindowsPowerShell",
                "v1.0",
                "Modules",
            ),
        ]
    )


def isolated_windows_env(
    *,
    localappdata: str | os.PathLike[str],
    home: str | os.PathLike[str],
    base: Mapping[str, str] | None = None,
    extra: Mapping[str, str] | None = None,
) -> dict[str, str]:
    """Return an env for a temp-state Windows E2E run.

    ``LOCALAPPDATA`` and ``FLASHCLI_HOME`` point at disposable directories and
    ``FLASHCLI_WINDOWS_FLAVOR_PROBE=0`` prevents the product's flavor guard
    from reading a real host registry install record.
    """

    env = dict(os.environ if base is None else base)
    env.update(WINDOWS_ISOLATION_DEFAULTS)
    if os.name == "nt":
        env["PSModulePath"] = windows_powershell_module_path(env)
    env.update(
        {
            "LOCALAPPDATA": str(localappdata),
            "FLASHCLI_HOME": str(home),
        }
    )
    if extra:
        env.update(extra)
    return env
