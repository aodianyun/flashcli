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
#   bash scripts/test.sh release
#   bash scripts/test.sh release-gpu
#   bash scripts/test.sh coverage
#   bash scripts/test.sh bench
#   bash scripts/test.sh gateway scheduler
#   bash scripts/test.sh pr --module gateway
#
# Profiles are defined in tests/profiles.json. A selected-but-skipped test is a
# failure; unselected tests are not collected.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PY="${PYTHON_BIN:-python3}"
exec "$PY" "$ROOT/scripts/test.py" "$@"
