"""Real ``flashcli run`` on the POSIX native-exec adapter fixture."""

from __future__ import annotations

import json

from support.acceptance import prepare_bundle, run_cli


def test_run_native_exec_bundle(flashcli_bin, cli_env, home):
    bundle = prepare_bundle("exec_echo", home)
    proc = run_cli(flashcli_bin, cli_env, "run", str(bundle), "--prompt", "hello", timeout=300)
    assert proc.returncode == 0, proc.stderr[-4000:]
    assert json.loads(proc.stdout)["echo"] == "hello"
