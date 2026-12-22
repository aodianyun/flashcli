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
#   python scripts/test.py gate                        # current OS correctness gate
#   python scripts/test.py gate --skip-gpu             # explicit, recorded GPU waiver
#   python scripts/test.py gate --with-wsl             # Windows: native + WSL Linux gate
#   python scripts/test.py install_smoke               # package + real install smoke
#   python scripts/test.py release                     # all platforms (Windows + WSL; Linux fails closed)
#   python scripts/test.py release --platform linux    # Linux host explicit partial release
#   bash scripts/test.sh release --check-env           # probe the selected release environment
#   bash scripts/test.sh release --list-steps          # print the step plan and budgets
#   bash scripts/test.sh release --fresh               # rerun every step, ignoring saved results
#   bash scripts/test.sh coverage
#   bash scripts/test.sh bench
#   bash scripts/test.sh gateway scheduler
#   bash scripts/test.sh pr --module gateway
#
# Profiles are defined in tests/profiles.json. A selected-but-skipped test is a
# failure; unselected tests are not collected. Profiles run the current OS
# variant by default; Windows --with-wsl explicitly adds the Linux variant in a
# dedicated flashserver_test_ubuntu24 WSL distro under D:\WSL (see scripts/test.py
# /docs/release_verification_standard.md).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PY="${PYTHON_BIN:-python3}"
exec "$PY" "$ROOT/scripts/test.py" "$@"
