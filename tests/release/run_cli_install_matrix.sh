#!/usr/bin/env bash
# Layer-3 fast matrix for the standalone CLI lifecycle (install/upgrade/uninstall).
# Runs inside install_smoke's disposable Linux test distro before the clean smoke.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
mkdir -p dist/test-reports
export PYTHONPATH="$ROOT/flashcli-bundle/src${PYTHONPATH:+:$PYTHONPATH}"
if ! python3 -c 'import pytest, pytest_timeout' >/dev/null 2>&1; then
  python3 -m pip install --quiet --disable-pip-version-check pytest pytest-timeout
fi
python3 -m pytest \
  tests/e2e/cli_install/test_cli_install.py \
  tests/e2e/cli_install/test_install_sh_lifecycle.py \
  -q --junitxml=dist/test-reports/cli-install-matrix-linux.xml
