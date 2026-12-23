#!/usr/bin/env bash
# Build the release Go binary set plus the versioned standalone bundle wheel.
#
# Usage: bash scripts/build_go_assets.sh [OUT_DIR]
#
# install_smoke uses this wrapper so the candidate run produces every asset
# that staging and upload require, including flashcli_bundle-*.whl.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/go}"

bash "$ROOT/scripts/build_go.sh" "$OUT"
bash "$ROOT/scripts/build_bundle_wheel.sh" "$OUT"
