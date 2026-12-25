#!/usr/bin/env bash
# Assemble one versioned release directory from the verified immutable snapshot.
#
# Usage:
#   bash scripts/build_release.sh --collect-only
#   bash scripts/build_release.sh --collect-only --linux
#   bash scripts/build_release.sh --collect-only --windows
#   bash scripts/build_release.sh --collect-only --go
#
# Output:
#   dist/release/v<version>/  (override with --out DIR)
#     CLI binaries, Linux desktop/embed packages, Windows installer/embed zip,
#     evidence/, release.json, sha256sums.txt
#
# Package producers run only through `python scripts/test.py` in isolated
# materialized trees. This script never rebuilds or writes formal outputs; it
# materializes the complete verified snapshot for staging.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODE="all"
COLLECT_ONLY=0
OUT=""
ALLOW_PARTIAL=0

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --all) MODE="all"; shift ;;
    --linux) MODE="linux"; shift ;;
    --windows) MODE="windows"; shift ;;
    --go) MODE="go"; shift ;;
    --collect-only) COLLECT_ONLY=1; shift ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --allow-partial) ALLOW_PARTIAL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

build_go=0
build_linux=0
build_windows=0
case "$MODE" in
  all) build_go=1; build_linux=1; build_windows=1 ;;
  linux) build_go=1; build_linux=1 ;;
  windows) build_go=1; build_windows=1 ;;
  go) build_go=1 ;;
  *) die "unknown mode: $MODE" ;;
esac

[ "$COLLECT_ONLY" = "1" ] \
  || die "build_release.sh only stages verified snapshots; run 'python scripts/test.py release' or 'install_smoke' to build, then pass --collect-only"

args=(--no-build --auto-assets)
case "$MODE" in
  linux) args+=(--linux-only) ;;
  windows) args+=(--windows-only) ;;
  go) args+=(--go-only) ;;
esac
if [ "$MODE" = "all" ] && [ "$ALLOW_PARTIAL" != "1" ]; then
  args+=(--verify-artifacts)
fi
[ -n "$OUT" ] && args+=(--stage "$OUT")
[ "$ALLOW_PARTIAL" = "1" ] && args+=(--allow-partial)
bash "$ROOT/scripts/release_go.sh" "${args[@]}"
