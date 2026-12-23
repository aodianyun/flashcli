"""Real-binary command-surface smoke for the standalone flashcli CLI.

Every top-level command and documented subcommand is invoked through the
compiled host binary in the same isolated lifecycle profile used for install
acceptance. Commands that need a real model/runtime (pull/run/serve) keep their
deep functional coverage in integration/e2e profiles; here their help and
argument-error surfaces are locked in.
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

from support.acceptance import prepare_bundle
from support.cli_lifecycle import TEST_VERSION_1, Lifecycle

TOP_LEVEL = (
    "bundle",
    "cache",
    "doctor",
    "du",
    "help",
    "models",
    "pull",
    "purge",
    "run",
    "serve",
    "uninstall",
    "upgrade",
    "version",
)

HELP_COMMANDS = (
    ("bundle",),
    ("bundle", "clean"),
    ("bundle", "install"),
    ("bundle", "sync"),
    ("bundle", "validate"),
    ("cache",),
    ("cache", "clean"),
    ("cache", "prune"),
    ("doctor",),
    ("du",),
    ("models",),
    ("models", "list"),
    ("models", "show"),
    ("pull",),
    ("run",),
    ("serve",),
    ("upgrade",),
    ("uninstall",),
    ("purge",),
    ("version",),
    ("completion",),
    ("completion", "bash"),
    ("completion", "fish"),
    ("completion", "powershell"),
    ("completion", "zsh"),
)


def _home(lc: Lifecycle) -> Path:
    return lc.make_dir(lc.work / "cli-home")


def _run(lc: Lifecycle, binary: Path, *args: str):
    return lc.cli(binary, *args, extra_env={"FLASHCLI_HOME": str(_home(lc))}, timeout=90)


def test_top_level_help_lists_all_commands(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    binary = Path(artifacts["v1"])
    proc = _run(lc, binary, "--help")
    assert proc.returncode == 0, proc.stderr
    for command in TOP_LEVEL:
        assert re.search(rf"(?m)^\s+{re.escape(command)}\s", proc.stdout), (
            f"{command} missing from top-level help:\n{proc.stdout}"
        )
    assert "completion" not in proc.stdout.split("Available Commands:", 1)[1].split("Flags:", 1)[0]
    proc = _run(lc, binary, "help", "version")
    assert proc.returncode == 0, proc.stderr
    assert "Print the flashcli version" in proc.stdout


@pytest.mark.parametrize("command", HELP_COMMANDS, ids=lambda parts: "-".join(parts))
def test_command_help_is_available(
    lc: Lifecycle, artifacts: dict[str, object], command: tuple[str, ...]
) -> None:
    proc = _run(lc, Path(artifacts["v1"]), *command, "--help")
    assert proc.returncode == 0, f"{command}: {proc.stdout}\n{proc.stderr}"
    output = proc.stdout + proc.stderr
    assert "Usage:" in output, f"{command}: {output}"


def test_version_command_and_flag(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    binary = Path(artifacts["v1"])
    assert lc.version(binary) == TEST_VERSION_1
    proc = lc.cli(binary, "--version")
    assert proc.returncode == 0, proc.stderr
    assert TEST_VERSION_1 in proc.stdout


def test_doctor_reports_host_without_gpu_requirement(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    proc = _run(lc, Path(artifacts["v1"]), "doctor")
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "[ok] flashcli-go" in proc.stdout


def test_empty_home_du_and_models_list(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    binary = Path(artifacts["v1"])
    home = _home(lc)
    proc = lc.cli(binary, "du", extra_env={"FLASHCLI_HOME": str(home)})
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "Disk usage" in proc.stdout and "total" in proc.stdout
    proc = lc.cli(binary, "models", "list", extra_env={"FLASHCLI_HOME": str(home)})
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "No cached bundles" in proc.stdout


def test_bundle_validate_and_models_show_local_fixture(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    binary = Path(artifacts["v1"])
    home = _home(lc)
    bundle = prepare_bundle("v4_python_echo", home)
    env = {"FLASHCLI_HOME": str(home)}
    proc = lc.cli(binary, "bundle", "validate", str(bundle), extra_env=env)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "[ok] bundle:" in proc.stdout
    proc = lc.cli(binary, "models", "show", str(bundle), extra_env=env)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "local_root:" in proc.stdout


def test_cleanup_commands_on_empty_home(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    binary = Path(artifacts["v1"])
    home = _home(lc)
    env = {"FLASHCLI_HOME": str(home)}
    proc = lc.cli(binary, "cache", "clean", "--yes", extra_env=env)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    proc = lc.cli(binary, "bundle", "clean", "--all", "--yes", extra_env=env)
    assert proc.returncode == 0, proc.stdout + proc.stderr


@pytest.mark.parametrize(
    "command",
    [
        ("pull",),
        ("run",),
        ("serve",),
        ("bundle", "install"),
        ("bundle", "sync"),
        ("bundle", "validate"),
    ],
    ids=lambda parts: "-".join(parts),
)
def test_commands_requiring_a_ref_fail_cleanly(
    lc: Lifecycle, artifacts: dict[str, object], command: tuple[str, ...]
) -> None:
    proc = _run(lc, Path(artifacts["v1"]), *command)
    assert proc.returncode != 0
    assert (proc.stdout + proc.stderr).strip()


@pytest.mark.parametrize("shell", ["bash", "fish", "powershell", "zsh"])
def test_completion_generates_script(
    lc: Lifecycle, artifacts: dict[str, object], shell: str
) -> None:
    proc = _run(lc, Path(artifacts["v1"]), "completion", shell)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert len(proc.stdout.strip()) > 100
    assert "flashcli" in proc.stdout
