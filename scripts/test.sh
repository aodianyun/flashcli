#!/usr/bin/env bash
# Profile-based test runner.
#
#   bash scripts/test.sh dev
#   bash scripts/test.sh pr
#   bash scripts/test.sh gateway
#   bash scripts/test.sh scheduler
#   bash scripts/test.sh heavy
#   bash scripts/test.sh flashhub
#   bash scripts/test.sh github
#   bash scripts/test.sh runtime
#   bash scripts/test.sh release                       # gate + host-applicable packages
#   bash scripts/test.sh release --target gate         # gate only
#   bash scripts/test.sh release --check-env           # probe the release environment only
#   bash scripts/test.sh release --list-steps          # print the step plan and budgets
#   bash scripts/test.sh release --fresh               # rerun every step, ignoring saved results
#   bash scripts/test.sh release --gpu                 # requires gate in the selection
#   bash scripts/test.sh release --target linux        # Linux amd64 packages only
#   bash scripts/test.sh release --target linux-arm64  # Linux arm64 packages only
#   bash scripts/test.sh release --target windows      # Windows packages only
#   python scripts/test.py release                     # Windows: Linux targets via WSL, then windows
#   bash scripts/test.sh coverage
#   bash scripts/test.sh bench
#   bash scripts/test.sh gateway scheduler
#   bash scripts/test.sh pr --module gateway
#
# Profiles are defined in tests/profiles.json. A selected-but-skipped test is a
# failure; unselected tests are not collected. On Windows the release Linux
# targets use/create a dedicated flashserver_test_ubuntu24 WSL distro under
# D:\WSL (see scripts/test.py /docs/release_verification_standard.md).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PY="${PYTHON_BIN:-python3}"
exec "$PY" "$ROOT/scripts/test.py" "$@"
