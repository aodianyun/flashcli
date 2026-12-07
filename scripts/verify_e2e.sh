#!/usr/bin/env bash
# Compatibility wrapper for the profile runner.
#
#   bash scripts/verify_e2e.sh                     -> scripts/test.sh pr
#   bash scripts/verify_e2e.sh --heavy             -> scripts/test.sh heavy
#   bash scripts/verify_e2e.sh --heavy --network   -> scripts/test.sh release (full host)
#   bash scripts/verify_e2e.sh --heavy --network --gpu -> release --gpu (requires gate)
#   bash scripts/verify_e2e.sh --no-build          -> reuse dist/go binaries
#
# Publishing requires the full gate (--heavy --network): on success this writes
# dist/e2e-pass.json for the current commit, which scripts/release_go.sh
# --upload checks before it will publish.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NETWORK=0
HEAVY=0
GPU=0
NO_BUILD=0
for arg in "$@"; do
  case "$arg" in
    --network) NETWORK=1 ;;
    --heavy) HEAVY=1 ;;
    --gpu) GPU=1 ;;
    --no-build) NO_BUILD=1 ;;
    -h|--help) sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done

case "$(uname -s)" in
  Linux) : ;;
  *) echo "acceptance tests run on Linux (use WSL on Windows)" >&2; exit 2 ;;
esac

ARGS=()
if [ "$HEAVY" = 1 ] && [ "$NETWORK" = 1 ]; then
  ARGS=(release)
  if [ "$GPU" = 1 ]; then
    ARGS+=(--gpu)
  fi
elif [ "$GPU" = 1 ]; then
  echo "--gpu requires --heavy --network (the release gate)" >&2
  exit 2
elif [ "$HEAVY" = 1 ]; then
  ARGS=(heavy)
elif [ "$NETWORK" = 1 ]; then
  ARGS=(pr flashhub)
else
  ARGS=(pr)
fi
if [ "$NO_BUILD" = 1 ]; then
  ARGS+=(--no-build)
fi

PY="${PYTHON_BIN:-python3}"
"$PY" "$ROOT/scripts/test.py" "${ARGS[@]}"

commit="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo unknown)"
mkdir -p "$ROOT/dist"
marker="$ROOT/dist/e2e-pass.json"
# A full release run already wrote the authoritative marker in test.py (with
# the actual selected targets and skip counts). Never overwrite it with a
# hardcoded target list.
if [ "$HEAVY" = 1 ] && [ "$NETWORK" = 1 ] && [ -f "$marker" ]; then
  if "$PY" - "$marker" "$commit" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
sys.exit(0 if d.get("commit") == sys.argv[2] and d.get("heavy") and d.get("network") else 1)
PY
  then
    echo "[e2e] reusing authoritative release marker dist/e2e-pass.json (commit $commit)"
    exit 0
  fi
fi
cat > "$marker" <<JSON
{"commit":"$commit","heavy":$([ "$HEAVY" = 1 ] && echo true || echo false),"network":$([ "$NETWORK" = 1 ] && echo true || echo false),"strict":true,"skipped":0,"profile":"$([ "$HEAVY" = 1 ] && [ "$NETWORK" = 1 ] && echo release || echo verify_e2e)","targets":$([ "$HEAVY" = 1 ] && [ "$NETWORK" = 1 ] && echo '["gate","linux","linux-arm64"]' || echo '[]'),"gpu_required":$([ "$GPU" = 1 ] && echo true || echo false),"at":"$(date -u +%Y-%m-%dT%H:%M:%SZ)"}
JSON
echo "[e2e] wrote dist/e2e-pass.json (commit $commit heavy=$HEAVY network=$NETWORK)"
