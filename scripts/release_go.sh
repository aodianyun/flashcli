#!/usr/bin/env bash
# Build and (optionally) publish flashcli-go release artifacts.
#
# Usage:
#   bash scripts/release_go.sh
#   bash scripts/release_go.sh --upload
#   bash scripts/release_go.sh --upload --notes-file dist/release-notes.md \
#     --windows-installer dist/windows/flashcli-desktop-setup-windows-amd64.exe
#   FLASHCLI_GO_TARGETS="linux/amd64" bash scripts/release_go.sh
#
# Publishing (--upload):
#   1. Require a clean worktree and HEAD == origin/<target> (default main).
#   2. Ensure tag v<version> exists at HEAD and is pushed (creates it if needed).
#   3. GitHub release: `gh` if available, else GitHub API with GITHUB_TOKEN/GH_TOKEN.
#   4. Gitee release: Gitee OpenAPI with GITEE_TOKEN; the tag is created on Gitee
#      if missing (mirror syncs git but not release attachments).
# Repo overrides: GITEE_REPO (default aodiansoft/flashcli), GH_REPO (default aodianyun/flashcli).
#
# Options:
#   --upload                     Publish to GitHub + Gitee after building.
#   --notes-file FILE            Release notes body (Markdown) for both hosts.
#   --windows-installer FILE     Include flashcli-desktop-setup-windows-amd64.exe as an asset.
#   --windows-server-installer FILE
#                                Include flashcli-server-setup-windows-amd64.exe as an asset.
#   --windows-embed FILE         Include flashserver-embed-windows-amd64.zip as an asset.
#   --linux-package FILE         Include a Linux runtime/desktop/embed package (repeatable).
#   --linux-evidence FILE        Linux package evidence JSON; colon-separated for
#                                amd64+arm64 (default dist/linux-package.json).
#   --stage DIR                  Staging directory (default dist/release/v<version>).
#   --auto-assets                Discover the standard Go/Linux/Windows build outputs.
#   --linux-only                 Collect Go + Linux only (implies --auto-assets).
#   --windows-only               Collect Go + Windows only (implies --auto-assets).
#   --go-only                    Collect Go binaries only (implies --auto-assets).
#   --allow-partial              Do not require every platform asset.
#   --no-build                   Use the existing dist/go binaries (do not rebuild).
#   --allow-non-target           Allow publishing from a branch other than the target.
#
# Environment:
#   FLASHCLI_RELEASE_TARGET      Target branch (default main).
#   FLASHCLI_WINDOWS_INSTALLER   Same as --windows-installer.
#   FLASHCLI_WINDOWS_SERVER_INSTALLER
#                                Same as --windows-server-installer.
#   FLASHCLI_WINDOWS_EMBED       Same as --windows-embed.
#   FLASHCLI_LINUX_PACKAGES      Colon-separated list; same as repeated --linux-package.
#   FLASHCLI_LINUX_EVIDENCE      Same as --linux-evidence.
#   FLASHCLI_ALLOW_NON_TARGET=1  Same as --allow-non-target.
#   FLASHCLI_SKIP_E2E_GATE=1     Skip the acceptance gate (tests only).
#   PYTHON_BIN                   Python for JSON helpers (default python3/python).
#
# Artifacts (dist/release/v<version>/):
#   flashcli-<os>-<arch>                     (stable name; releases/latest/download/<name>)
#   flashserver-<os>-<arch>                  (stable name)
#   flashserver-agent-<os>-<arch>            (stable name)
#   flashserver-setup-<os>-<arch>            (stable name)
#   *.deb / *.tar.gz / *.exe / *.zip         (Linux/Windows package assets)
#   evidence/                                (package evidence JSON)
#   release.json                             (version/commit/asset manifest)
#   sha256sums.txt                           (every root-level asset)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ASSET_ROOT="${FLASHCLI_ASSET_ROOT:-$ROOT/dist}"
OUT="${FLASHCLI_GO_DIST:-$ASSET_ROOT/go}"
GH_REPO="${GH_REPO:-aodianyun/flashcli}"
GITEE_REPO="${GITEE_REPO:-aodiansoft/flashcli}"
TARGET="${FLASHCLI_RELEASE_TARGET:-main}"
UPLOAD=0
ALLOW_NON_TARGET="${FLASHCLI_ALLOW_NON_TARGET:-0}"
NOTES_FILE=""
WINDOWS_INSTALLER="${FLASHCLI_WINDOWS_INSTALLER:-}"
WINDOWS_SERVER_INSTALLER="${FLASHCLI_WINDOWS_SERVER_INSTALLER:-}"
LINUX_PACKAGES=()
LINUX_EVIDENCE="${FLASHCLI_LINUX_EVIDENCE:-$ASSET_ROOT/linux-package.json:$ASSET_ROOT/linux-package-arm64.json}"
WINDOWS_EMBED="${FLASHCLI_WINDOWS_EMBED:-}"
AUTO_ASSETS=0
ALLOW_PARTIAL=0
NO_BUILD=0
ONLY=""
STAGE_OVERRIDE=""

die() { echo "error: $*" >&2; exit 1; }

# require_e2e_gate refuses to publish without a full acceptance run for this
# exact commit. `bash scripts/test.sh release` (full host gate) and
# `scripts/verify_e2e.sh --heavy --network` both write the marker.
require_e2e_gate() {
  if [ "${FLASHCLI_SKIP_E2E_GATE:-0}" = "1" ]; then
    echo "[i] acceptance gate skipped (FLASHCLI_SKIP_E2E_GATE=1; tests only)"
    return 0
  fi
  local marker="$ROOT/dist/e2e-pass.json"
  local head
  head="$(git -C "$ROOT" rev-parse HEAD)"
  [ -f "$marker" ] || die "no acceptance evidence: run 'bash scripts/test.sh release' (full host gate) or 'bash scripts/verify_e2e.sh --heavy --network' on this commit"
  "$PY_BIN" -c 'import json,sys
d=json.load(open(sys.argv[1]))
sys.exit(0 if d.get("commit")==sys.argv[2] and d.get("heavy") and d.get("network") and d.get("strict") is True and int(d.get("skipped", -1))==0 else 1)' \
    "$marker" "$head" \
    || die "acceptance evidence in $marker is stale or incomplete (need a strict, zero-skip full release gate including 'gate' for $head)"
  echo "[ok] full acceptance gate ($head)"
}

usage() {
  sed -n '2,35p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --upload) UPLOAD=1; shift ;;
    --notes-file) NOTES_FILE="${2:-}"; shift 2 ;;
    --windows-installer) WINDOWS_INSTALLER="${2:-}"; shift 2 ;;
    --windows-server-installer) WINDOWS_SERVER_INSTALLER="${2:-}"; shift 2 ;;
    --windows-embed) WINDOWS_EMBED="${2:-}"; shift 2 ;;
    --linux-package) LINUX_PACKAGES+=("${2:-}"); shift 2 ;;
    --linux-evidence) LINUX_EVIDENCE="${2:-}"; shift 2 ;;
    --stage) STAGE_OVERRIDE="${2:-}"; shift 2 ;;
    --auto-assets) AUTO_ASSETS=1; shift ;;
    --allow-partial) ALLOW_PARTIAL=1; shift ;;
    --no-build) NO_BUILD=1; shift ;;
    --linux-only) AUTO_ASSETS=1; ONLY="linux"; shift ;;
    --windows-only) AUTO_ASSETS=1; ONLY="windows"; shift ;;
    --go-only) AUTO_ASSETS=1; ONLY="go"; shift ;;
    --allow-non-target) ALLOW_NON_TARGET=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

if [ -n "${FLASHCLI_LINUX_PACKAGES:-}" ]; then
  IFS=':' read -r -a _linux_env <<<"$FLASHCLI_LINUX_PACKAGES"
  for _pkg in "${_linux_env[@]}"; do
    [ -n "$_pkg" ] && LINUX_PACKAGES+=("$_pkg")
  done
fi

PY_BIN="${PYTHON_BIN:-}"
if [ -z "$PY_BIN" ]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1; then PY_BIN="$candidate"; break; fi
  done
fi

VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' \
  "$ROOT/pyproject.toml" | head -1)"
[ -n "$VERSION" ] || die "cannot read version from pyproject.toml"
TAG="v${VERSION}"

if [ "$UPLOAD" = "1" ]; then
  echo "release version: ${VERSION}"
  echo "release target:  ${TARGET}"
  [ -z "$(git -C "$ROOT" status --porcelain --untracked-files=no)" ] \
    || die "working tree is not clean; commit or stash changes before publishing"
  branch="$(git -C "$ROOT" rev-parse --abbrev-ref HEAD)"
  if [ "$branch" != "$TARGET" ] && [ "$ALLOW_NON_TARGET" != "1" ]; then
    die "current branch is '$branch', expected '$TARGET' (use FLASHCLI_ALLOW_NON_TARGET=1 only for tests)"
  fi
  if git -C "$ROOT" fetch -q origin "$TARGET" 2>/dev/null; then
    if [ "$ALLOW_NON_TARGET" != "1" ] && \
       [ "$(git -C "$ROOT" rev-parse HEAD)" != "$(git -C "$ROOT" rev-parse "origin/${TARGET}")" ]; then
      die "HEAD is not equal to origin/${TARGET}; push the release commit first"
    fi
  elif [ "$ALLOW_NON_TARGET" != "1" ]; then
    die "cannot fetch origin/${TARGET}; refusing to release an unverified branch"
  fi
  if [ "$TARGET" = "main" ] && [ "$ALLOW_NON_TARGET" != "1" ]; then
    if git -C "$ROOT" fetch -q origin dev 2>/dev/null; then
      main_head="$(git -C "$ROOT" rev-parse "origin/main")"
      dev_head="$(git -C "$ROOT" rev-parse "origin/dev")"
      [ "$main_head" = "$dev_head" ] \
        || die "origin/main is not origin/dev; fast-forward main from dev before publishing"
    else
      die "cannot fetch origin/dev; refusing to publish a main that may not come from dev"
    fi
  fi
fi

if [ "$NO_BUILD" != "1" ]; then
  bash "$ROOT/scripts/build_go.sh" "$OUT"
fi

discover_linux() {
  local arch name
  for arch in amd64 arm64; do
    for name in \
      "flashserver-linux-${arch}.deb" \
      "flashcli-desktop-linux-${arch}.deb" \
      "flashcli-desktop-linux-${arch}.tar.gz" \
      "flashserver-embed-linux-${arch}.tar.gz"; do
      if [ -f "$ASSET_ROOT/linux/$name" ]; then
        LINUX_PACKAGES+=("$ASSET_ROOT/linux/$name")
      fi
    done
  done
}

discover_windows() {
  if [ -z "$WINDOWS_INSTALLER" ] && [ -f "$ASSET_ROOT/windows/flashcli-desktop-setup-windows-amd64.exe" ]; then
    WINDOWS_INSTALLER="$ASSET_ROOT/windows/flashcli-desktop-setup-windows-amd64.exe"
  fi
  if [ -z "$WINDOWS_SERVER_INSTALLER" ] && [ -f "$ASSET_ROOT/windows-server/flashcli-server-setup-windows-amd64.exe" ]; then
    WINDOWS_SERVER_INSTALLER="$ASSET_ROOT/windows-server/flashcli-server-setup-windows-amd64.exe"
  fi
  if [ -z "$WINDOWS_EMBED" ] && [ -f "$ASSET_ROOT/windows-embed/flashserver-embed-windows-amd64.zip" ]; then
    WINDOWS_EMBED="$ASSET_ROOT/windows-embed/flashserver-embed-windows-amd64.zip"
  fi
}

WANT_LINUX=0
WANT_WINDOWS=0
case "$ONLY" in
  ""|linux) WANT_LINUX=1 ;;
esac
case "$ONLY" in
  ""|windows) WANT_WINDOWS=1 ;;
esac

if [ "$AUTO_ASSETS" = "1" ]; then
  if [ "$WANT_LINUX" = "1" ] && [ "${#LINUX_PACKAGES[@]}" -eq 0 ]; then
    discover_linux
  fi
  if [ "$WANT_WINDOWS" = "1" ]; then
    discover_windows
  fi
  if [ "$ALLOW_PARTIAL" != "1" ]; then
    missing=()
    go_assets=()
    # Honor FLASHCLI_GO_TARGETS instead of always requiring both Linux arches.
    for target in ${FLASHCLI_GO_TARGETS:-linux/amd64 linux/arm64}; do
      go_os="${target%%/*}"
      go_arch="${target##*/}"
      for cmd in flashcli flashserver flashserver-agent; do
        go_assets+=("${cmd}-${go_os}-${go_arch}")
      done
      setup="flashserver-setup-${go_os}-${go_arch}"
      [ "$go_os" = "windows" ] && setup="${setup}.exe"
      go_assets+=("$setup")
    done
    # Windows setup/agent are always built for the Windows installers.
    go_assets+=(flashserver-agent-windows-amd64.exe flashserver-setup-windows-amd64.exe)
    for name in "${go_assets[@]}"; do
      [ -f "$OUT/$name" ] || missing+=("$OUT/$name")
    done
    case "$ONLY" in
      ""|linux)
        for arch in amd64 arm64; do
          for name in \
            "flashserver-linux-${arch}.deb" \
            "flashcli-desktop-linux-${arch}.deb" \
            "flashcli-desktop-linux-${arch}.tar.gz" \
            "flashserver-embed-linux-${arch}.tar.gz"; do
            [ -f "$ASSET_ROOT/linux/$name" ] || missing+=("$ASSET_ROOT/linux/$name")
          done
        done
        ;;
    esac
    case "$ONLY" in
      ""|windows)
        for name in \
          "$ASSET_ROOT/windows/flashcli-desktop-setup-windows-amd64.exe" \
          "$ASSET_ROOT/windows-server/flashcli-server-setup-windows-amd64.exe" \
          "$ASSET_ROOT/windows-embed/flashserver-embed-windows-amd64.zip"; do
          [ -f "$name" ] || missing+=("$name")
        done
        ;;
    esac
    if [ "${#missing[@]}" -gt 0 ]; then
      printf 'missing release asset: %s\n' "${missing[@]}" >&2
      die "build the missing platform (Linux/Windows) or pass --allow-partial"
    fi
  fi
fi

STAGE="${STAGE_OVERRIDE:-${FLASHCLI_RELEASE_STAGE:-$ASSET_ROOT/release/v${VERSION}}}"
[ -n "$STAGE" ] || die "stage directory is empty"
case "$STAGE" in
  "/"|"${HOME:-}"|"$ROOT") die "refusing unsafe stage path: $STAGE" ;;
esac
rm -rf "$STAGE"
mkdir -p "$STAGE/evidence"

WIN_ASSET="flashcli-desktop-setup-windows-amd64.exe"
if [ -z "$WINDOWS_INSTALLER" ] && [ -n "${FLASHCLI_WINDOWS_INSTALLER:-}" ]; then
  WINDOWS_INSTALLER="$FLASHCLI_WINDOWS_INSTALLER"
fi
# Publish stable, unversioned names so releases/latest/download/<name> always
# works; the release tag carries the version.
for f in "$OUT"/flashcli-* "$OUT"/flashserver-*; do
  [ -f "$f" ] || continue
  name="$(basename "$f")"
  if [ -n "$WINDOWS_INSTALLER" ] && [ "$name" = "flashserver-setup-windows-amd64.exe" ]; then
    continue
  fi
  cp "$f" "$STAGE/$name"
done
if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_INSTALLER" ]; then
  [ -f "$WINDOWS_INSTALLER" ] || die "Windows installer not found: $WINDOWS_INSTALLER"
  [ "$(basename "$WINDOWS_INSTALLER")" = "$WIN_ASSET" ] \
    || die "Windows installer must be named $WIN_ASSET"
  if command -v sha256sum >/dev/null 2>&1; then
    win_sha="$(sha256sum "$WINDOWS_INSTALLER" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    win_sha="$(shasum -a 256 "$WINDOWS_INSTALLER" | awk '{print $1}')"
  else
    die "neither sha256sum nor shasum is available"
  fi
  EVIDENCE="${FLASHCLI_WINDOWS_EVIDENCE:-$ASSET_ROOT/windows-package.json}"
  [ -f "$EVIDENCE" ] || die "missing Windows package evidence: $EVIDENCE (run 'python scripts/test.py release --target windows')"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows package evidence"
  "$PY_BIN" - "$EVIDENCE" "$VERSION" "$WIN_ASSET" "$win_sha" "$UPLOAD" <<'PY' \
    || die "Windows package evidence does not match $WIN_ASSET or lacks install smoke (rerun release --target windows)"
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
ok = (
    record.get("version") == sys.argv[2]
    and record.get("name") == sys.argv[3]
    and str(record.get("sha256", "")).lower() == sys.argv[4].lower()
    and (sys.argv[5] != "1" or record.get("install_smoke") is True)
)
sys.exit(0 if ok else 1)
PY
  cp "$WINDOWS_INSTALLER" "$STAGE/$WIN_ASSET"
  echo "Windows installer sha256: $win_sha"
fi

WIN_SERVER_ASSET="flashcli-server-setup-windows-amd64.exe"
if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_SERVER_INSTALLER" ]; then
  [ -f "$WINDOWS_SERVER_INSTALLER" ] || die "Windows server installer not found: $WINDOWS_SERVER_INSTALLER"
  [ "$(basename "$WINDOWS_SERVER_INSTALLER")" = "$WIN_SERVER_ASSET" ] \
    || die "Windows server installer must be named $WIN_SERVER_ASSET"
  if command -v sha256sum >/dev/null 2>&1; then
    win_server_sha="$(sha256sum "$WINDOWS_SERVER_INSTALLER" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    win_server_sha="$(shasum -a 256 "$WINDOWS_SERVER_INSTALLER" | awk '{print $1}')"
  else
    die "neither sha256sum nor shasum is available"
  fi
  SERVER_EVIDENCE="${FLASHCLI_WINDOWS_SERVER_EVIDENCE:-$ASSET_ROOT/windows-server-package.json}"
  [ -f "$SERVER_EVIDENCE" ] || die "missing Windows server package evidence: $SERVER_EVIDENCE"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows server package evidence"
  "$PY_BIN" - "$SERVER_EVIDENCE" "$VERSION" "$WIN_SERVER_ASSET" "$win_server_sha" "$UPLOAD" <<'PY' \
    || die "Windows server package evidence does not match $WIN_SERVER_ASSET or lacks install smoke"
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
ok = (
    record.get("version") == sys.argv[2]
    and record.get("name") == sys.argv[3]
    and str(record.get("sha256", "")).lower() == sys.argv[4].lower()
    and (sys.argv[5] != "1" or record.get("install_smoke") is True)
)
sys.exit(0 if ok else 1)
PY
  cp "$WINDOWS_SERVER_INSTALLER" "$STAGE/$WIN_SERVER_ASSET"
  echo "Windows server installer sha256: $win_server_sha"
fi

WIN_EMBED_ASSET="flashserver-embed-windows-amd64.zip"
if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_EMBED" ]; then
  [ -f "$WINDOWS_EMBED" ] || die "Windows embed package not found: $WINDOWS_EMBED"
  [ "$(basename "$WINDOWS_EMBED")" = "$WIN_EMBED_ASSET" ] \
    || die "Windows embed package must be named $WIN_EMBED_ASSET"
  if command -v sha256sum >/dev/null 2>&1; then
    win_embed_sha="$(sha256sum "$WINDOWS_EMBED" | awk '{print $1}')"
  else
    win_embed_sha="$(shasum -a 256 "$WINDOWS_EMBED" | awk '{print $1}')"
  fi
  EVIDENCE="${FLASHCLI_WINDOWS_EVIDENCE:-$ASSET_ROOT/windows-package.json}"
  [ -f "$EVIDENCE" ] || die "missing Windows package evidence: $EVIDENCE"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows package evidence"
  "$PY_BIN" - "$EVIDENCE" "$VERSION" "$WIN_EMBED_ASSET" "$win_embed_sha" <<'PY' \
    || die "Windows package evidence does not match $WIN_EMBED_ASSET (rerun release --target windows)"
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
embed = record.get("embed") or {}
ok = record.get("version") == sys.argv[2] and embed.get("name") == sys.argv[3] and str(embed.get("sha256", "")).lower() == sys.argv[4].lower()
sys.exit(0 if ok else 1)
PY
  cp "$WINDOWS_EMBED" "$STAGE/$WIN_EMBED_ASSET"
  echo "Windows embed sha256: $win_embed_sha"
fi

if [ "$WANT_LINUX" = "1" ] && [ "${#LINUX_PACKAGES[@]}" -gt 0 ]; then
  for pkg in "${LINUX_PACKAGES[@]}"; do
    [ -f "$pkg" ] || die "Linux package not found: $pkg"
    base="$(basename "$pkg")"
    case "$base" in
      "flashserver-linux-amd64.deb"|"flashserver-linux-arm64.deb"|\
      "flashcli-desktop-linux-amd64.deb"|"flashcli-desktop-linux-arm64.deb"|\
      "flashserver-embed-linux-amd64.tar.gz"|"flashserver-embed-linux-arm64.tar.gz"|\
      "flashcli-desktop-linux-amd64.tar.gz"|"flashcli-desktop-linux-arm64.tar.gz")
        stable="$base" ;;
      "flashserver_${VERSION}_amd64.deb") stable="flashserver-linux-amd64.deb" ;;
      "flashserver_${VERSION}_arm64.deb") stable="flashserver-linux-arm64.deb" ;;
      "flashcli-desktop_${VERSION}_amd64.deb") stable="flashcli-desktop-linux-amd64.deb" ;;
      "flashcli-desktop_${VERSION}_arm64.deb") stable="flashcli-desktop-linux-arm64.deb" ;;
      "flashserver-embed-${VERSION}-linux-x86_64.tar.gz") stable="flashserver-embed-linux-amd64.tar.gz" ;;
      "flashserver-embed-${VERSION}-linux-arm64.tar.gz") stable="flashserver-embed-linux-arm64.tar.gz" ;;
      "flashcli-desktop-${VERSION}-linux-x86_64.tar.gz") stable="flashcli-desktop-linux-amd64.tar.gz" ;;
      "flashcli-desktop-${VERSION}-linux-arm64.tar.gz") stable="flashcli-desktop-linux-arm64.tar.gz" ;;
      *) die "unexpected Linux package name: $base" ;;
    esac
    cp "$pkg" "$STAGE/$stable"
    echo "Linux package: $stable"
  done

  EVIDENCE_FILES=()
  IFS=':' read -r -a _evidence <<<"$LINUX_EVIDENCE"
  for _ev in "${_evidence[@]}"; do
    [ -f "$_ev" ] && EVIDENCE_FILES+=("$_ev")
  done
  if [ "${#EVIDENCE_FILES[@]}" -gt 0 ]; then
    [ -n "$PY_BIN" ] || die "python3/python is required to verify Linux package evidence"
    "$PY_BIN" - "$VERSION" "$UPLOAD" "${EVIDENCE_FILES[@]}" -- "${LINUX_PACKAGES[@]}" <<'PY' \
      || die "Linux package evidence does not match the supplied packages or lacks install smoke"
import hashlib, json, os, sys
version, upload = sys.argv[1], sys.argv[2] == "1"
args = sys.argv[3:]
sep = args.index("--")
evidence, paths = args[:sep], args[sep + 1:]
packages = {}
for path in evidence:
    record = json.load(open(path, encoding="utf-8"))
    if record.get("version") != version:
        sys.exit(1)
    for p in record.get("packages", []):
        packages[p.get("name")] = p
for path in paths:
    name = os.path.basename(path)
    p = packages.get(name)
    if not p:
        sys.exit(1)
    digest = hashlib.sha256(open(path, "rb").read()).hexdigest()
    if str(p.get("sha256", "")).lower() != digest:
        sys.exit(1)
    if upload and (name.endswith(".deb") or name.endswith(".exe")) and p.get("install_smoke") is not True:
        # arm64 packages are built/smoked on arm64 hardware; an amd64 release
        # host records install_smoke=false for them explicitly.
        if "arm64" not in name:
            sys.exit(1)
PY
  elif [ "$UPLOAD" = "1" ]; then
    die "missing Linux package evidence: $LINUX_EVIDENCE (run release --target linux)"
  else
    echo "[i] Linux package evidence not found; staging only: $LINUX_EVIDENCE"
  fi
fi

for f in "$ASSET_ROOT"/linux-package*.json "$ASSET_ROOT"/windows-package.json "$ASSET_ROOT"/windows-server-package.json; do
  [ -f "$f" ] && cp "$f" "$STAGE/evidence/"
done

if command -v sha256sum >/dev/null 2>&1; then
  sha_cmd=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
  sha_cmd=(shasum -a 256)
else
  die "neither sha256sum nor shasum is available"
fi
# Cover every staged asset (Go binaries and platform packages), not just the
# Go binaries. Evidence stays under evidence/ and is not an upload asset.
checksum_files=()
for f in "$STAGE"/*; do
  [ -f "$f" ] || continue
  [ "$(basename "$f")" = "sha256sums.txt" ] && continue
  checksum_files+=("$(basename "$f")")
done
( cd "$STAGE" && "${sha_cmd[@]}" "${checksum_files[@]}" > sha256sums.txt )

ASSETS=()
for f in "$STAGE"/*; do
  [ -f "$f" ] || continue
  case "$(basename "$f")" in
    release.json) continue ;;
  esac
  ASSETS+=("$f")
done
[ "${#ASSETS[@]}" -gt 0 ] || die "no release assets found in $STAGE"

"$PY_BIN" - "$STAGE" "$VERSION" "$TAG" "$ROOT" <<'PY'
import json, os, subprocess, sys
from datetime import datetime, timezone
stage, version, tag, root = sys.argv[1:5]
try:
    commit = subprocess.check_output(["git", "-C", root, "rev-parse", "HEAD"], text=True).strip()
except Exception:
    commit = ""
assets = sorted(
    name for name in os.listdir(stage)
    if os.path.isfile(os.path.join(stage, name)) and name not in ("release.json", "sha256sums.txt")
)
evidence = sorted(os.listdir(os.path.join(stage, "evidence"))) if os.path.isdir(os.path.join(stage, "evidence")) else []
record = {
    "version": version,
    "tag": tag,
    "commit": commit,
    "generated_at": datetime.now(timezone.utc).isoformat(),
    "assets": assets,
    "evidence": evidence,
}
with open(os.path.join(stage, "release.json"), "w", encoding="utf-8") as fh:
    json.dump(record, fh, indent=2)
    fh.write("\n")
PY

NOTES_BODY="flashcli-go ${VERSION} (static binaries + sha256sums)"
if [ -n "$NOTES_FILE" ]; then
  [ -f "$NOTES_FILE" ] || die "notes file not found: $NOTES_FILE"
  NOTES_BODY="$(cat "$NOTES_FILE")"
fi

_json_id() {
  "$PY_BIN" -c "import sys,json;print(json.load(sys.stdin).get('id',''))" 2>/dev/null || true
}

_json_release_body() {
  "$PY_BIN" - "$TAG" "$VERSION" "$TARGET" "$NOTES_BODY" <<'PY'
import json, sys
tag, version, target, body = sys.argv[1:5]
print(json.dumps({
    "tag_name": tag,
    "target_commitish": target,
    "name": f"flashcli {version}",
    "body": body,
}))
PY
}

ensure_tag() {
  local head remote_head
  head="$(git -C "$ROOT" rev-parse HEAD)"
  if git -C "$ROOT" rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
    local local_head
    local_head="$(git -C "$ROOT" rev-parse "refs/tags/$TAG^{}")"
    [ "$local_head" = "$head" ] || die "tag $TAG points to $local_head, not HEAD $head"
  else
    if [ -n "$NOTES_FILE" ]; then
      [ -f "$NOTES_FILE" ] || die "notes file not found: $NOTES_FILE"
      git -C "$ROOT" tag -a "$TAG" "$head" -F "$NOTES_FILE"
    else
      git -C "$ROOT" tag -a "$TAG" "$head" -m "flashcli $VERSION"
    fi
    echo "[i] created local annotated tag $TAG"
  fi

  if git -C "$ROOT" ls-remote --tags origin "refs/tags/$TAG" 2>/dev/null | grep -q "refs/tags/$TAG$"; then
    remote_head="$(git -C "$ROOT" ls-remote --tags origin "refs/tags/$TAG^{}" 2>/dev/null | awk '{print $1}')"
    if [ -z "$remote_head" ]; then
      remote_head="$(git -C "$ROOT" ls-remote --tags origin "refs/tags/$TAG" 2>/dev/null | awk '{print $1}')"
    fi
    [ "$remote_head" = "$head" ] || die "remote tag $TAG points to $remote_head, not HEAD $head"
    echo "[i] tag $TAG already on origin"
    return 0
  fi

  git -C "$ROOT" push origin "$TAG" \
    || die "failed to push tag $TAG; publish requires the tag on origin"
  echo "[ok] pushed tag $TAG to origin"
}

publish_github() {
  local notes_args=()
  if [ -n "$NOTES_FILE" ]; then
    notes_args=(--notes-file "$NOTES_FILE")
  else
    notes_args=(--notes "$NOTES_BODY")
  fi
  if command -v gh >/dev/null 2>&1; then
    echo "GitHub: gh release ${TAG} ..."
    if gh release view "$TAG" >/dev/null 2>&1; then
      gh release upload "$TAG" "${ASSETS[@]}" --clobber \
        || { echo "error: gh release upload failed for $TAG" >&2; return 1; }
      gh release edit "$TAG" --title "flashcli ${VERSION}" "${notes_args[@]}" \
        || { echo "error: gh release edit failed for $TAG" >&2; return 1; }
    else
      gh release create "$TAG" "${ASSETS[@]}" \
        --title "flashcli ${VERSION}" "${notes_args[@]}" \
        || { echo "error: gh release create failed for $TAG" >&2; return 1; }
    fi
    echo "[ok] GitHub ${TAG}"
    return 0
  fi
  local tok="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
  if [ -z "$tok" ]; then
    echo "[i] gh not found and GITHUB_TOKEN/GH_TOKEN unset �?skipping GitHub upload"
    return 0
  fi
  local api="https://api.github.com/repos/${GH_REPO}"
  local rid resp code body
  rid="$(curl -sS -H "Authorization: token ${tok}" "${api}/releases/tags/${TAG}" | _json_id)"
  if [ -z "$rid" ]; then
    local payload
    payload="$(_json_release_body)"
    resp="$(curl -sS -w $'\n%{http_code}' -X POST -H "Authorization: token ${tok}" \
      -H "Accept: application/vnd.github+json" "${api}/releases" \
      --data-binary "$payload")"
    code="$(printf '%s' "$resp" | tail -n1)"; body="$(printf '%s' "$resp" | sed '$d')"
    rid="$(printf '%s' "$body" | _json_id)"
    if [ -z "$rid" ]; then
      echo "error: GitHub create release failed (HTTP ${code}): ${body}" >&2
      return 1
    fi
  fi
  local f
  for f in "${ASSETS[@]}"; do
    # -f is not enough: GitHub signals a duplicate/malformed asset with a 422
    # JSON body, and silently keeping the old binary would mislabel a release.
    resp="$(curl -sS -w $'\n%{http_code}' -X POST -H "Authorization: token ${tok}" \
      -H "Content-Type: application/octet-stream" --data-binary "@${f}" \
      "https://uploads.github.com/repos/${GH_REPO}/releases/${rid}/assets?name=$(basename "$f")")"
    code="$(printf '%s' "$resp" | tail -n1)"
    case "$code" in
      200|201) ;;
      *)
        echo "error: GitHub upload failed for $(basename "$f") (HTTP ${code}): $(printf '%s' "$resp" | sed '$d')" >&2
        return 1 ;;
    esac
    echo "  [ok] github <= $(basename "$f")"
  done
  echo "[ok] GitHub ${TAG}"
}

publish_gitee() {
  if [ -z "${GITEE_TOKEN:-}" ]; then
    echo "[i] GITEE_TOKEN unset �?skipping Gitee upload (release attachments are not auto-mirrored)"
    return 0
  fi
  case "${GITEE_TOKEN}" in
    ghp_*|github_pat_*)
      echo "error: GITEE_TOKEN looks like a GitHub token; use a Gitee personal access token" >&2
      return 1 ;;
  esac
  local api="https://gitee.com/api/v5/repos/${GITEE_REPO}"
  local sha
  sha="$(git -C "$ROOT" rev-parse "refs/tags/$TAG")"

  echo "Gitee: ensuring tag ${TAG} ..."
  local resp code body
  resp="$(curl -sS -w $'\n%{http_code}' -X POST "${api}/tags" \
    -d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" -d "refs=${sha}" -d "message=flashcli ${VERSION}")"
  code="$(printf '%s' "$resp" | tail -n1)"; body="$(printf '%s' "$resp" | sed '$d')"
  if [ "$code" = "201" ] || [ "$code" = "200" ]; then
    echo "[ok] Gitee tag ${TAG} created"
  elif printf '%s' "$body" | grep -qiE '已存在|already exists|exist'; then
    echo "[i] Gitee tag ${TAG} already exists"
  else
    echo "error: Gitee create tag failed (HTTP ${code}): ${body}" >&2
    return 1
  fi

  local rid
  rid="$(curl -sS "${api}/releases/tags/${TAG}?access_token=${GITEE_TOKEN}" | _json_id)"
  if [ -z "$rid" ]; then
    echo "Gitee: creating release ${TAG} ..."
    local body_args=(-d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" -d "name=flashcli ${VERSION}" -d "target_commitish=${TARGET}")
    if [ -n "$NOTES_FILE" ]; then
      body_args+=(--data-urlencode "body@${NOTES_FILE}")
    else
      body_args+=(--data-urlencode "body=${NOTES_BODY}")
    fi
    resp="$(curl -sS -w $'\n%{http_code}' -X POST "${api}/releases" "${body_args[@]}")"
    code="$(printf '%s' "$resp" | tail -n1)"; body="$(printf '%s' "$resp" | sed '$d')"
    rid="$(printf '%s' "$body" | _json_id)"
    if [ -z "$rid" ]; then
      echo "error: Gitee create release failed (HTTP ${code}): ${body}" >&2
      return 1
    fi
  fi

  local f
  for f in "${ASSETS[@]}"; do
    resp="$(curl -sS -w $'\n%{http_code}' -X POST "${api}/releases/${rid}/attach_files" \
      -F "access_token=${GITEE_TOKEN}" -F "file=@${f}")"
    code="$(printf '%s' "$resp" | tail -n1)"
    if [ "$code" = "201" ] || [ "$code" = "200" ]; then
      echo "  [ok] gitee <= $(basename "$f")"
    else
      echo "error: Gitee upload failed for $(basename "$f") (HTTP ${code}): $(printf '%s' "$resp" | sed '$d')" >&2
      return 1
    fi
  done
  echo "[ok] Gitee ${TAG} (${GITEE_REPO})"
}

if [ "$UPLOAD" = "1" ]; then
  [ -n "$PY_BIN" ] || die "python3/python is required for release API helpers"
  require_e2e_gate
  ensure_tag
  failed=0
  publish_github || failed=1
  publish_gitee || failed=1
  [ "$failed" = "0" ] || die "one or more release uploads failed"
else
  echo "[ok] release assets in $STAGE"
  echo "    publish: GITHUB_TOKEN=... GITEE_TOKEN=... bash scripts/release_go.sh --upload"
  echo "    (or: gh auth login; GITEE_TOKEN=<gitee-token> bash scripts/release_go.sh --upload)"
fi
