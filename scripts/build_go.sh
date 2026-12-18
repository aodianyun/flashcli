#!/usr/bin/env bash
# Build flashcli-go RELEASE binaries + sha256sums.
#
# Release/packaging only. For local tests use scripts/build_dev_bins.sh: it
# builds just the two Linux/amd64 binaries that pytest actually needs.
#
# Usage: bash scripts/build_go.sh [OUT_DIR]
#
# Version is single-sourced from root pyproject.toml [project].version and
# injected via -ldflags. Produces:
#   dist/go/flashcli-<os>-<arch>[.exe]
#   dist/go/flashserver-*(packaging inputs)
#   dist/go/sha256sums.txt
#
# Environment:
#   FLASHCLI_GO_TARGETS            packaging targets (default: linux/amd64 linux/arm64)
#   FLASHCLI_WINDOWS_CLI_TARGETS   standalone Windows CLI targets (default: windows/amd64)
#   FLASHCLI_SETUP_WINDOWS_TARGETS Windows setup/agent targets (default: windows/amd64)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/go}"
GO_PKG="github.com/aodianyun/flashcli/go/internal/version.Version"

read_version() {
  # Do not depend on Python here: source installs run on minimal Ubuntu images
  # where python3 may not be installed. pyproject.toml keeps one [project]
  # version line, so a shell/awk parse is sufficient.
  sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' \
    "$ROOT/pyproject.toml" | head -1
}

VERSION="$(read_version)"
if [ -z "$VERSION" ]; then
  echo "error: empty version" >&2
  exit 1
fi
GO="${GO:-go}"
echo "flashcli-go version: $VERSION (go: $GO)"

mkdir -p "$OUT"
targets=("${FLASHCLI_GO_TARGETS:-linux/amd64 linux/arm64}")
for target in ${targets[*]}; do
  goos="${target%%/*}"
  goarch="${target##*/}"
  for cmd in flashcli flashserver flashserver-agent; do
    name="${cmd}-${goos}-${goarch}"
    if [ "$goos" = "windows" ]; then name="${name}.exe"; fi
    echo "building $name ..."
    ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
        "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -X ${GO_PKG}=${VERSION}" \
        -o "$OUT/$name" "./cmd/$cmd" )
  done
  setup_name="flashserver-setup-${goos}-${goarch}"
  [ "$goos" = "windows" ] && setup_name="${setup_name}.exe"
  echo "building $setup_name ..."
  ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -X ${GO_PKG}=${VERSION}" \
      -o "$OUT/$setup_name" ./cmd/flashserver-setup )
done

# The standalone Windows CLI is a published release asset. Build it separately
# from the Linux packaging targets (default: windows/amd64).
for target in ${FLASHCLI_WINDOWS_CLI_TARGETS:-windows/amd64}; do
  [ -n "$target" ] || continue
  goos="${target%%/*}"
  goarch="${target##*/}"
  ext=""
  if [ "$goos" = "windows" ]; then ext=".exe"; fi
  for cmd in flashcli flashserver; do
    name="${cmd}-${goos}-${goarch}${ext}"
    echo "building $name ..."
    ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
        "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -X ${GO_PKG}=${VERSION}" \
        -o "$OUT/$name" "./cmd/$cmd" )
  done
done

# Windows setup needs the Linux binaries in its asset directory; build the
# Windows installer for the default release architecture as well.
for target in ${FLASHCLI_SETUP_WINDOWS_TARGETS:-windows/amd64}; do
  goos="${target%%/*}"
  goarch="${target##*/}"
  name="flashserver-setup-${goos}-${goarch}.exe"
  echo "building $name ..."
  ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -X ${GO_PKG}=${VERSION}" \
      -o "$OUT/$name" ./cmd/flashserver-setup )
  agent_name="flashserver-agent-${goos}-${goarch}.exe"
  echo "building $agent_name ..."
  ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -X ${GO_PKG}=${VERSION}" \
      -o "$OUT/$agent_name" ./cmd/flashserver-agent )
done

if command -v sha256sum >/dev/null 2>&1; then
  sha_cmd=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
  sha_cmd=(shasum -a 256)
else
  echo "error: neither sha256sum nor shasum is available" >&2
  exit 1
fi
( cd "$OUT" && "${sha_cmd[@]}" flashcli-* flashserver-* > sha256sums.txt )
# Normalize the binary-mode marker some sha256sum builds emit (`hash *name`).
sed -i -E 's/^([0-9a-fA-F]{64}) \*/\1  /' "$OUT/sha256sums.txt"
echo "artifacts in $OUT:"
ls -1 "$OUT"
