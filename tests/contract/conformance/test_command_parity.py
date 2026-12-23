"""Anti-omission gate: the Go CLI must cover the expected command surface.

Discovers the Go command tree via cobra's hidden ``__complete`` and asserts it
covers the historical Python-host surface (kept as the contract checklist).
Adding/removing a command without updating the surface below fails here.
"""

from __future__ import annotations

import subprocess
from pathlib import Path

# Historical Python-host command surface (contract checklist).
PYTHON_COMMANDS = {
    "pull",
    "run",
    "serve",
    "doctor",
    "models",
    "models list",
    "models show",
    "bundle",
    "bundle sync",
    "bundle clean",
    "bundle validate",
    "bundle install",
}

# Python commands folded into a surviving command instead of a separate one.
PYTHON_COMMANDS_FOLDED = {
    "models envs": "models show",
}

# Commands intentionally Go-only (no Python equivalent).
GO_ONLY_COMMANDS = {
    "version",
    "upgrade",
    "uninstall",
    "purge",
    "cache",
    "cache clean",
    "cache prune",
    "du",
}

_COBRA_BUILTINS = {"completion", "help"}
_CLI_DOC = Path(__file__).resolve().parents[3] / "docs" / "cli_guide.md"


def _complete(binary: Path, path: list[str]) -> list[str]:
    proc = subprocess.run(
        [str(binary), "__complete", *path, ""],
        capture_output=True,
        text=True,
    )
    names = []
    for line in proc.stdout.splitlines():
        if not line or line.startswith(":"):
            continue
        name = line.split("\t", 1)[0].strip()
        if name and name not in _COBRA_BUILTINS:
            names.append(name)
    return names


def _go_commands(binary: Path) -> set[str]:
    commands: set[str] = set()
    for top in _complete(binary, []):
        commands.add(top)
        for sub in _complete(binary, [top]):
            commands.add(f"{top} {sub}")
    return commands


def test_folded_python_commands_exist(go_binary: Path) -> None:
    go_commands = _go_commands(go_binary)
    for old, target in PYTHON_COMMANDS_FOLDED.items():
        assert target in go_commands, f"{old} was folded into missing command {target}"


def test_go_covers_python_commands(go_binary: Path) -> None:
    go_commands = _go_commands(go_binary)
    missing = sorted(PYTHON_COMMANDS - go_commands)
    assert not missing, f"Go host is missing Python commands: {missing}"

    undocumented = sorted(go_commands - PYTHON_COMMANDS - GO_ONLY_COMMANDS)
    assert not undocumented, (
        f"Go host has commands not accounted for in the surface map: {undocumented}. "
        f"Add them to GO_ONLY_COMMANDS if intentional."
    )


def test_cli_guide_documents_all_commands(go_binary: Path) -> None:
    text = _CLI_DOC.read_text(encoding="utf-8")
    missing = [cmd for cmd in sorted(_go_commands(go_binary)) if f"flashcli {cmd}" not in text]
    assert not missing, f"docs/cli_guide.md is missing: {missing}"
    # Cobra's completion command is intentionally hidden from `flashcli -h`
    # but still documented and callable.
    assert "flashcli completion" in text
    assert "flashcli weights" not in text
