#!/usr/bin/env bash
# Build the versioned flashcli-bundle wheel into OUT_DIR.
#
# Usage: bash scripts/build_bundle_wheel.sh [OUT_DIR]
#
# The wheel is a published standalone CLI asset and is also embedded in the
# desktop/embed packages. Its version comes from flashcli-bundle/pyproject.toml
# (independent from the host version).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/go}"
PY_BIN="${PYTHON_BIN:-}"
if [ -z "$PY_BIN" ]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1; then PY_BIN="$candidate"; break; fi
  done
fi
[ -n "$PY_BIN" ] || { echo "error: python3/python is required to build the flashcli-bundle wheel" >&2; exit 1; }
mkdir -p "$OUT"
rm -f "$OUT"/flashcli_bundle-*.whl
if command -v uv >/dev/null 2>&1; then
  uv build --wheel --out-dir "$OUT" "$ROOT/flashcli-bundle" >/dev/null
else
  "$PY_BIN" -m pip wheel --no-deps --no-build-isolation --wheel-dir "$OUT" "$ROOT/flashcli-bundle" >/dev/null
fi
wheel="$(ls "$OUT"/flashcli_bundle-*.whl 2>/dev/null | tail -n1 || true)"
[ -n "$wheel" ] || { echo "error: no flashcli_bundle wheel was produced" >&2; exit 1; }
echo "$wheel"
