"""Real ``flashcli run`` on v3/v4 Python bundles.

The host creates the bundle venv and re-execs the infer entry. Nothing is mocked.
"""

from __future__ import annotations

import pytest

from support.acceptance import prepare_bundle, run_cli


@pytest.mark.parametrize("fixture", ["python_echo", "v4_python_echo"])
def test_run_python_bundle(flashcli_bin, cli_env, home, fixture):
    bundle = prepare_bundle(fixture, home)
    proc = run_cli(flashcli_bin, cli_env, "run", str(bundle), "--prompt", "hello", timeout=900)
    assert proc.returncode == 0, proc.stderr[-4000:]
    out = proc.stdout
    # The python backend reports completion (the entry result is not always JSON).
    assert "Done. result type=dict" in out
    assert "Using bundle-local weights" in out
