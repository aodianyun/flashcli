"""Locate a real POSIX shell for tests and profile steps on Windows.

The ``WindowsApps`` ``bash.exe`` alias launches the default WSL distro (or
fails when WSL is not installed). Windows tests and build steps need Git for
Windows Bash, which sees the Windows Go/Python toolchains on PATH.
"""

from __future__ import annotations

import os
import shutil
from collections.abc import Mapping
from pathlib import Path


def resolve_bash(env: Mapping[str, str] | None = None) -> str:
    """Prefer Git for Windows Bash over the WindowsApps WSL bash stub."""
    env = os.environ if env is None else env
    override = env.get("FLASHCLI_BASH", "").strip()
    if override:
        return override
    git = shutil.which("git", path=env.get("PATH"))
    if git:
        root = Path(git).resolve().parent.parent
        for candidate in (root / "bin" / "bash.exe", root / "usr" / "bin" / "bash.exe"):
            if candidate.is_file():
                return str(candidate)
    for key in ("ProgramFiles", "ProgramFiles(x86)"):
        base = env.get(key, "").strip()
        if not base:
            continue
        candidate = Path(base) / "Git" / "bin" / "bash.exe"
        if candidate.is_file():
            return str(candidate)
    return "bash"
