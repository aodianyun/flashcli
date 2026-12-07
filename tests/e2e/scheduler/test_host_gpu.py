"""Real host GPU reporting used by scheduler placement."""

from __future__ import annotations

from support.acceptance import FIXTURES, run_cli


def test_models_show_reports_this_machine(flashcli_bin, cli_env):
    bundle = FIXTURES / "v4_python_echo"
    proc = run_cli(flashcli_bin, cli_env, "models", "show", str(bundle), timeout=120)
    assert proc.returncode == 0, proc.stderr
    out = proc.stdout
    assert "local_root:" in out
    assert "this machine:" in out
    assert "supported (1)" in out
