"""Live FlashHub acceptance: real API + manifest resolution.

This file is only collected by the ``flashhub``/``release`` profiles. Cheap:
fetches the repo index and manifest only (``models show``), so it is safe to run
before a release.
"""

from __future__ import annotations

import os

from support.acceptance import run_cli

REF = os.environ.get("FLASHCLI_ACCEPTANCE_REF", "rsi-flashrt/qwen35_4b_nvfp4:1.0.1")


def test_live_manifest_resolves(flashcli_bin, cli_env, tmp_path):
    env = dict(cli_env)
    env.pop("FLASHCLI_RUNTIME_ENV_KEY", None)  # use the real host key
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    proc = run_cli(flashcli_bin, env, "models", "show", REF, timeout=180)
    assert proc.returncode == 0, (proc.stdout + proc.stderr)[-4000:]
    out = proc.stdout
    assert "ref:" in out
    assert REF in out


def test_live_app_install_dry_run(flashcli_bin, cli_env, tmp_path):
    env = dict(cli_env)
    env.pop("FLASHCLI_RUNTIME_ENV_KEY", None)
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    proc = run_cli(flashcli_bin, env, "app", "install", "xym/grok", "--dry-run", timeout=180)
    assert proc.returncode == 0, (proc.stdout + proc.stderr)[-4000:]
    out = proc.stdout
    assert "DRY RUN" in out
    assert "Models:" in out
    assert "windows" in out or "linux" in out or "darwin" in out
