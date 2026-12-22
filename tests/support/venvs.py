"""Platform-neutral access to files created by Python's venv module."""

from __future__ import annotations

from pathlib import Path


def venv_python(venv: Path) -> Path:
    """Return the interpreter path created in a venv, whichever layout it uses."""
    for candidate in (venv / "Scripts" / "python.exe", venv / "bin" / "python"):
        if candidate.is_file():
            return candidate
    raise FileNotFoundError(f"no Python interpreter found under {venv}")
