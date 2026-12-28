#!/usr/bin/env bash
# Build and (optionally) publish flashcli-go release artifacts.
#
# Usage:
#   bash scripts/release_go.sh
#   bash scripts/release_go.sh --upload --no-build
#   bash scripts/release_go.sh --upload --no-build --notes-file dist/release-notes.md \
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
#   --windows-wsl-installer FILE Include flashcli-desktop-setup-windows-wsl-amd64.exe as an asset.
#   --windows-embed FILE         Include flashserver-embed-windows-amd64.zip as an asset.
#   --linux-package FILE         Include a Linux desktop/embed package (repeatable).
#   --linux-evidence FILE        Linux package evidence JSON; colon-separated for
#                                amd64+arm64 (default dist/linux-package.json).
#   --stage DIR                  Staging directory (default dist/release/v<version>).
#   --auto-assets                Discover the standard Go/Linux/Windows build outputs.
#   --linux-only                 Collect Go + Linux only (implies --auto-assets).
#   --windows-only               Collect Go + Windows only (implies --auto-assets).
#   --go-only                    Collect the CLI binaries only (implies --auto-assets).
#   --allow-partial              Do not require every platform asset.
#   --no-build                   Use the verified snapshot (or sandbox FLASHCLI_* outputs); never rebuild.
#   --allow-non-target           Allow publishing from a branch other than the target.
#   --verify-artifacts           Validate final artifact/evidence hashes before staging.
#   --allow-single-host          Debug only: permit upload when one host credential is absent.
#
# Environment:
#   FLASHCLI_RELEASE_TARGET      Target branch (default main).
#   FLASHCLI_GO_TARGETS          Linux packaging/CLI targets (default linux/amd64 linux/arm64).
#   FLASHCLI_WINDOWS_CLI_TARGETS Windows CLI targets (default windows/amd64).
#   FLASHCLI_WINDOWS_INSTALLER   Same as --windows-installer.
#   FLASHCLI_WINDOWS_WSL_INSTALLER Same as --windows-wsl-installer.
#   FLASHCLI_WINDOWS_EMBED       Same as --windows-embed.
#   FLASHCLI_LINUX_PACKAGES      Colon-separated list; same as repeated --linux-package.
#   FLASHCLI_LINUX_EVIDENCE      Same as --linux-evidence.
#   FLASHCLI_ALLOW_NON_TARGET=1  Same as --allow-non-target.
#   FLASHCLI_SKIP_E2E_GATE=1     Skip the acceptance gate (tests only).
#   PYTHON_BIN                   Python for JSON helpers (default python3/python).
#
# Published assets (dist/release/v<version>/):
#   flashcli-linux-<arch>                    (CLI binary)
#   flashcli-windows-<arch>.exe              (CLI binary)
#   flashcli-desktop-linux-<arch>.deb        (Linux desktop + shared runtime)
#   flashcli-desktop-setup-windows-amd64.exe (Windows desktop installer, native)
#   flashcli-desktop-setup-windows-wsl-amd64.exe (Windows desktop installer, WSL)
#   flashserver-embed-linux-<arch>.tar.gz    (third-party host-embed package)
#   flashserver-embed-windows-amd64.zip      (third-party host-embed package)
#   sha256sums.txt                           (every published asset)
#   evidence/, release.json                  (local verification metadata, not uploaded)
#
# Everything else a package needs (flashserver, flashserver-agent,
# flashserver-setup) travels inside those packages and is not published as a
# standalone asset.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ASSET_ROOT="${FLASHCLI_ASSET_ROOT:-$ROOT/dist}"
OUT="${FLASHCLI_GO_DIST:-$ASSET_ROOT/go}"
GH_REPO="${GH_REPO:-aodianyun/flashcli}"
GITEE_REPO="${GITEE_REPO:-aodiansoft/flashcli}"
TARGET="${FLASHCLI_RELEASE_TARGET:-main}"
UPLOAD=0
VERIFY_ARTIFACTS=0
ALLOW_NON_TARGET="${FLASHCLI_ALLOW_NON_TARGET:-0}"
NOTES_FILE=""
WINDOWS_INSTALLER="${FLASHCLI_WINDOWS_INSTALLER:-}"
WINDOWS_WSL_INSTALLER="${FLASHCLI_WINDOWS_WSL_INSTALLER:-}"
LINUX_PACKAGES=()
LINUX_EVIDENCE="${FLASHCLI_LINUX_EVIDENCE:-$ASSET_ROOT/linux-package.json:$ASSET_ROOT/linux-package-arm64.json}"
WINDOWS_EMBED="${FLASHCLI_WINDOWS_EMBED:-}"
AUTO_ASSETS=0
ALLOW_PARTIAL=0
NO_BUILD=0
ONLY=""
STAGE_OVERRIDE=""
ALLOW_SINGLE_HOST="${FLASHCLI_ALLOW_SINGLE_HOST:-0}"
ARTIFACT_SESSION=""
ARTIFACT_CACHE=""
ARTIFACT_SET=""

die() { echo "error: $*" >&2; exit 1; }

sha256_file() {
  local path="$1" out
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum -- "$path" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 -- "$path" | awk '{print $1}')"
  else
    die "neither sha256sum nor shasum is available"
  fi
  # GNU coreutils escapes a line whose filename contains a backslash (for
  # example a Windows path passed from Git Bash): "\<hash>  <path>".
  out="${out#\\}"
  out="${out%$'\r'}"
  printf '%s\n' "$out"
}

# require_e2e_gate refuses to publish without full all-platform acceptance
# evidence for this exact commit: a strict, zero-skip gate result for both
# Linux and Windows plus matching install-smoke package evidence.
require_e2e_gate() {
  if [ "${FLASHCLI_SKIP_E2E_GATE:-0}" = "1" ]; then
    echo "[i] acceptance gate skipped (FLASHCLI_SKIP_E2E_GATE=1; tests only)"
    return 0
  fi
  local marker="$ASSET_ROOT/e2e-pass.json"
  local head head_tree
  head="$(git -C "$ROOT" rev-parse HEAD)"
  head_tree="$(git -C "$ROOT" rev-parse "${head}^{tree}")"
  [ -f "$marker" ] || die "no acceptance evidence: run 'python scripts/test.py release' on a Windows host with WSL (or explicitly run gate + install_smoke for both platforms on this commit)"
  "$PY_BIN" "$ROOT/scripts/release_gate_evidence.py" "$marker" "$head" "$head_tree" \
    || die "acceptance evidence in $marker is stale or incomplete (need a strict, zero-skip gate result for both Linux and Windows on $head)"
  echo "[ok] full all-platform acceptance gate ($head)"
}

usage() {
  sed -n '2,63p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --upload) UPLOAD=1; shift ;;
    --verify-artifacts) VERIFY_ARTIFACTS=1; shift ;;
    --notes-file) NOTES_FILE="${2:-}"; shift 2 ;;
    --windows-installer) WINDOWS_INSTALLER="${2:-}"; shift 2 ;;
    --windows-wsl-installer) WINDOWS_WSL_INSTALLER="${2:-}"; shift 2 ;;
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
    --allow-single-host) ALLOW_SINGLE_HOST=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

if [ "$UPLOAD" = "1" ] || [ "$VERIFY_ARTIFACTS" = "1" ]; then
  VALIDATE=1
else
  VALIDATE=0
fi

if [ "$UPLOAD" = "1" ] && [ "$NO_BUILD" != "1" ]; then
  die "--upload requires --no-build so publication consumes a previously verified snapshot"
fi
if [ "$VERIFY_ARTIFACTS" = "1" ] && [ "$NO_BUILD" != "1" ]; then
  die "--verify-artifacts requires --no-build so verification cannot rebuild what it validates"
fi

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

# Formal no-build/verify/publish operations consume the immutable snapshot
# produced by `python scripts/test.py release`. Explicit FLASHCLI_GO_DIST or
# FLASHCLI_ASSET_ROOT remain test-only sandbox inputs for release script tests.
if [ -z "${FLASHCLI_GO_DIST:-}" ] && [ -z "${FLASHCLI_ASSET_ROOT:-}" ] && \
   { [ "$NO_BUILD" = "1" ] || [ "$VERIFY_ARTIFACTS" = "1" ] || [ "$UPLOAD" = "1" ]; }; then
  [ -n "$PY_BIN" ] || die "python is required to resolve the immutable release snapshot"
  resolved="$("$PY_BIN" "$ROOT/scripts/release_session.py" resolve-snapshot --root "$ROOT" | tr -d '\r')" \
    || die "cannot resolve an immutable artifact snapshot; run python scripts/test.py release first"
  mapfile -t artifact_fields < <("$PY_BIN" -c \
    'import json,sys; d=json.loads(sys.argv[1]); print(d["session_id"]); print(d["cache_root"]); print(d["destination"]); print(d["set_id"])' \
    "$resolved" | tr -d '\r')
  [ "${#artifact_fields[@]}" -eq 4 ] || die "invalid artifact resolver response"
  ARTIFACT_SESSION="${artifact_fields[0]}"
  ARTIFACT_CACHE="${artifact_fields[1]}"
  artifact_root="${artifact_fields[2]}"
  ARTIFACT_SET="${artifact_fields[3]}"
  if command -v cygpath >/dev/null 2>&1; then
    artifact_root="$(cygpath -u "$artifact_root")"
  fi
  ASSET_ROOT="$artifact_root/dist"
  OUT="$ASSET_ROOT/go"
  LINUX_EVIDENCE="$ASSET_ROOT/linux-package.json:$ASSET_ROOT/linux-package-arm64.json"
  cleanup_artifact_session() {
    if [ -n "$ARTIFACT_SESSION" ] && [ -n "$ARTIFACT_CACHE" ]; then
      "$PY_BIN" "$ROOT/scripts/release_artifacts.py" --cache "$ARTIFACT_CACHE" \
        finish-session --session-id "$ARTIFACT_SESSION" >/dev/null 2>&1 || true
    fi
  }
  trap cleanup_artifact_session EXIT
  echo "[ok] immutable artifact snapshot ${ARTIFACT_SET}"
fi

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
  bash "$ROOT/scripts/build_bundle_wheel.sh" "$OUT" >/dev/null
fi

cli_asset_name() {
  local target="$1" goos goarch name
  goos="${target%%/*}"
  goarch="${target##*/}"
  name="flashcli-${goos}-${goarch}"
  if [ "$goos" = "windows" ]; then name="${name}.exe"; fi
  printf '%s\n' "$name"
}

# CLI binaries selected by --linux-only / --windows-only / --go-only / default.
desired_cli_targets() {
  local target
  case "$ONLY" in
    linux)
      for target in ${FLASHCLI_GO_TARGETS:-linux/amd64 linux/arm64}; do
        if [ "${target%%/*}" = "linux" ]; then printf '%s\n' "$target"; fi
      done
      ;;
    windows)
      for target in ${FLASHCLI_WINDOWS_CLI_TARGETS:-windows/amd64}; do
        if [ -n "$target" ]; then printf '%s\n' "$target"; fi
      done
      ;;
    *)
      for target in ${FLASHCLI_GO_TARGETS:-linux/amd64 linux/arm64}; do
        if [ "${target%%/*}" = "linux" ]; then printf '%s\n' "$target"; fi
      done
      for target in ${FLASHCLI_WINDOWS_CLI_TARGETS:-windows/amd64}; do
        if [ -n "$target" ]; then printf '%s\n' "$target"; fi
      done
      ;;
  esac
}

discover_linux() {
  local arch name
  for arch in amd64 arm64; do
    for name in \
      "flashcli-desktop-linux-${arch}.deb" \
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
  if [ -z "$WINDOWS_WSL_INSTALLER" ] && [ -f "$ASSET_ROOT/windows/flashcli-desktop-setup-windows-wsl-amd64.exe" ]; then
    WINDOWS_WSL_INSTALLER="$ASSET_ROOT/windows/flashcli-desktop-setup-windows-wsl-amd64.exe"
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
    # Honor FLASHCLI_GO_TARGETS / FLASHCLI_WINDOWS_CLI_TARGETS instead of
    # always requiring both Linux arches plus the Windows CLI.
    for target in $(desired_cli_targets); do
      go_assets+=("$(cli_asset_name "$target")")
    done
    for name in "${go_assets[@]}"; do
      [ -f "$OUT/$name" ] || missing+=("$OUT/$name")
    done
    case "$ONLY" in
      ""|linux)
        for arch in amd64 arm64; do
          for name in \
            "flashcli-desktop-linux-${arch}.deb" \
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
          "$ASSET_ROOT/windows/flashcli-desktop-setup-windows-wsl-amd64.exe" \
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

STAGE="${STAGE_OVERRIDE:-${FLASHCLI_RELEASE_STAGE:-$ROOT/dist/release/v${VERSION}}}"
[ -n "$STAGE" ] || die "stage directory is empty"
case "$STAGE" in
  "/"|"${HOME:-}"|"$ROOT") die "refusing unsafe stage path: $STAGE" ;;
esac
rm -rf "$STAGE"
mkdir -p "$STAGE/evidence"

WIN_ASSET="flashcli-desktop-setup-windows-amd64.exe"
WIN_WSL_ASSET="flashcli-desktop-setup-windows-wsl-amd64.exe"
if [ -z "$WINDOWS_INSTALLER" ] && [ -n "${FLASHCLI_WINDOWS_INSTALLER:-}" ]; then
  WINDOWS_INSTALLER="$FLASHCLI_WINDOWS_INSTALLER"
fi
if [ -z "$WINDOWS_WSL_INSTALLER" ] && [ -n "${FLASHCLI_WINDOWS_WSL_INSTALLER:-}" ]; then
  WINDOWS_WSL_INSTALLER="$FLASHCLI_WINDOWS_WSL_INSTALLER"
fi
# Publish stable, unversioned names so releases/latest/download/<name> always
# works; the release tag carries the version. Only CLI binaries are published
# standalone; the runtime binaries travel inside the desktop/embed packages.
for target in $(desired_cli_targets); do
  name="$(cli_asset_name "$target")"
  [ -f "$OUT/$name" ] || die "missing CLI asset: $OUT/$name (run scripts/build_go.sh)"
  cp "$OUT/$name" "$STAGE/$name"
done
shopt -s nullglob
wheel_files=("$OUT"/flashcli_bundle-*.whl)
shopt -u nullglob
[ "${#wheel_files[@]}" -gt 0 ] || die "missing flashcli bundle wheel in $OUT (run scripts/build_bundle_wheel.sh)"
[ "${#wheel_files[@]}" -eq 1 ] || die "expected exactly one flashcli bundle wheel in $OUT, found ${#wheel_files[@]}: ${wheel_files[*]}"
wheel_asset="$(basename "${wheel_files[0]}")"
cp "${wheel_files[0]}" "$STAGE/$wheel_asset"
if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_INSTALLER" ]; then
  [ -f "$WINDOWS_INSTALLER" ] || die "Windows installer not found: $WINDOWS_INSTALLER"
  [ "$(basename "$WINDOWS_INSTALLER")" = "$WIN_ASSET" ] \
    || die "Windows installer must be named $WIN_ASSET"
  win_sha="$(sha256_file "$WINDOWS_INSTALLER")"
  EVIDENCE="${FLASHCLI_WINDOWS_EVIDENCE:-$ASSET_ROOT/windows-package.json}"
  [ -f "$EVIDENCE" ] || die "missing Windows native package evidence: $EVIDENCE (run 'python scripts/test.py install_smoke' on Windows)"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows package evidence"
  "$PY_BIN" - "$EVIDENCE" "$VERSION" "$WIN_ASSET" "$win_sha" "$VALIDATE" "native" <<'PY' \
    || die "Windows native package evidence does not match $WIN_ASSET or lacks install smoke (rerun install_smoke on Windows)"
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
ok = (
    record.get("version") == sys.argv[2]
    and record.get("flavor") == sys.argv[6]
    and record.get("name") == sys.argv[3]
    and str(record.get("sha256", "")).lower() == sys.argv[4].lower()
    and (
        sys.argv[5] != "1"
        or (
            record.get("install_smoke") is True
            and record.get("cleanup_ok") is True
            and record.get("host_install_override") is not True
            and isinstance(record.get("clean_vm"), dict)
            and record["clean_vm"].get("cleanup_ok") is True
        )
    )
)
sys.exit(0 if ok else 1)
PY
  cp "$WINDOWS_INSTALLER" "$STAGE/$WIN_ASSET"
  echo "Windows native installer sha256: $win_sha"
fi

if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_WSL_INSTALLER" ]; then
  [ -f "$WINDOWS_WSL_INSTALLER" ] || die "Windows WSL installer not found: $WINDOWS_WSL_INSTALLER"
  [ "$(basename "$WINDOWS_WSL_INSTALLER")" = "$WIN_WSL_ASSET" ] \
    || die "Windows WSL installer must be named $WIN_WSL_ASSET"
  win_wsl_sha="$(sha256_file "$WINDOWS_WSL_INSTALLER")"
  EVIDENCE="${FLASHCLI_WINDOWS_WSL_EVIDENCE:-$ASSET_ROOT/windows-wsl-package.json}"
  [ -f "$EVIDENCE" ] || die "missing Windows WSL package evidence: $EVIDENCE (run 'python scripts/test.py install_smoke' on Windows)"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows package evidence"
  "$PY_BIN" - "$EVIDENCE" "$VERSION" "$WIN_WSL_ASSET" "$win_wsl_sha" "$VALIDATE" "wsl" <<'PY' \
    || die "Windows WSL package evidence does not match $WIN_WSL_ASSET or lacks install smoke (rerun install_smoke on Windows)"
import json, sys
record = json.load(open(sys.argv[1], encoding="utf-8"))
ok = (
    record.get("version") == sys.argv[2]
    and record.get("flavor") == sys.argv[6]
    and record.get("name") == sys.argv[3]
    and str(record.get("sha256", "")).lower() == sys.argv[4].lower()
    and (
        sys.argv[5] != "1"
        or (
            record.get("install_smoke") is True
            and record.get("cleanup_ok") is True
            and record.get("host_install_override") is not True
            and isinstance(record.get("clean_vm"), dict)
            and record["clean_vm"].get("cleanup_ok") is True
        )
    )
)
sys.exit(0 if ok else 1)
PY
  cp "$WINDOWS_WSL_INSTALLER" "$STAGE/$WIN_WSL_ASSET"
  echo "Windows WSL installer sha256: $win_wsl_sha"
fi

WIN_EMBED_ASSET="flashserver-embed-windows-amd64.zip"
if [ "$WANT_WINDOWS" = "1" ] && [ -n "$WINDOWS_EMBED" ]; then
  [ -f "$WINDOWS_EMBED" ] || die "Windows embed package not found: $WINDOWS_EMBED"
  [ "$(basename "$WINDOWS_EMBED")" = "$WIN_EMBED_ASSET" ] \
    || die "Windows embed package must be named $WIN_EMBED_ASSET"
  win_embed_sha="$(sha256_file "$WINDOWS_EMBED")"
  EVIDENCE="${FLASHCLI_WINDOWS_EVIDENCE:-$ASSET_ROOT/windows-package.json}"
  [ -f "$EVIDENCE" ] || die "missing Windows package evidence: $EVIDENCE"
  [ -n "$PY_BIN" ] || die "python3/python is required to verify Windows package evidence"
  "$PY_BIN" - "$EVIDENCE" "$VERSION" "$WIN_EMBED_ASSET" "$win_embed_sha" <<'PY' \
    || die "Windows package evidence does not match $WIN_EMBED_ASSET (rerun install_smoke on Windows)"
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
      "flashcli-desktop-linux-amd64.deb"|"flashcli-desktop-linux-arm64.deb"|\
      "flashserver-embed-linux-amd64.tar.gz"|"flashserver-embed-linux-arm64.tar.gz")
        stable="$base" ;;
      "flashcli-desktop_${VERSION}_amd64.deb") stable="flashcli-desktop-linux-amd64.deb" ;;
      "flashcli-desktop_${VERSION}_arm64.deb") stable="flashcli-desktop-linux-arm64.deb" ;;
      "flashserver-embed-${VERSION}-linux-x86_64.tar.gz") stable="flashserver-embed-linux-amd64.tar.gz" ;;
      "flashserver-embed-${VERSION}-linux-arm64.tar.gz") stable="flashserver-embed-linux-arm64.tar.gz" ;;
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
    "$PY_BIN" - "$VERSION" "$VALIDATE" "${EVIDENCE_FILES[@]}" -- "${LINUX_PACKAGES[@]}" <<'PY' \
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
        packages[p.get("name")] = (p, record)
for path in paths:
    name = os.path.basename(path)
    entry = packages.get(name)
    if not entry:
        sys.exit(1)
    p, owner = entry
    digest = hashlib.sha256(open(path, "rb").read()).hexdigest()
    if str(p.get("sha256", "")).lower() != digest:
        sys.exit(1)
    if upload and (name.endswith(".deb") or name.endswith(".exe")) and p.get("install_smoke") is not True:
        # arm64 packages are built/smoked on arm64 hardware; an amd64 release
        # host records install_smoke=false for them explicitly.
        if "arm64" not in name:
            sys.exit(1)
    if upload and owner.get("cleanup_ok") is not True:
        sys.exit(1)
    if upload and owner.get("host_install_override") is True:
        sys.exit(1)
PY
  elif [ "$VALIDATE" = "1" ]; then
    die "missing Linux package evidence: $LINUX_EVIDENCE (run install_smoke on Linux/22.04)"
  else
    echo "[i] Linux package evidence not found; staging only: $LINUX_EVIDENCE"
  fi
fi

for f in "$ASSET_ROOT"/linux-package*.json "$ASSET_ROOT"/windows-package.json "$ASSET_ROOT"/windows-wsl-package.json; do
  [ -f "$f" ] && cp "$f" "$STAGE/evidence/"
done
for f in "$ASSET_ROOT"/cli-install-smoke-*.json; do
  [ -f "$f" ] && cp "$f" "$STAGE/evidence/"
done
for f in "$ASSET_ROOT"/test-reports/cli-install-matrix-*.xml; do
  [ -f "$f" ] && cp "$f" "$STAGE/evidence/"
done

if [ "$VALIDATE" = "1" ]; then
  for required in \
    flashcli-linux-amd64 flashcli-linux-arm64 flashcli-windows-amd64.exe "$wheel_asset" \
    flashcli-desktop-linux-amd64.deb flashserver-embed-linux-amd64.tar.gz \
    flashcli-desktop-linux-arm64.deb flashserver-embed-linux-arm64.tar.gz \
    flashcli-desktop-setup-windows-amd64.exe \
    flashcli-desktop-setup-windows-wsl-amd64.exe \
    flashserver-embed-windows-amd64.zip; do
    [ -f "$STAGE/$required" ] \
      || die "upload requires the complete published asset set: missing $required"
  done
  [ -n "$PY_BIN" ] || die "python3/python is required to verify standalone CLI acceptance evidence"
  "$PY_BIN" - "$ASSET_ROOT" "$OUT" "$VERSION" "$wheel_asset" "$VALIDATE" <<'PY' \
    || die "standalone CLI install/smoke evidence is missing, failed, skipped, stale, or left cleanup state"
import hashlib
import json
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

asset_root, out_dir, version, wheel_asset, upload = sys.argv[1:6]
root = Path(asset_root)
out = Path(out_dir)

def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()

expected_binary = {
    "linux": out / "flashcli-linux-amd64",
    "windows": out / "flashcli-windows-amd64.exe",
}
for platform in ("linux", "windows"):
    record_path = root / f"cli-install-smoke-{platform}.json"
    if not record_path.is_file():
        sys.exit(f"missing CLI smoke record: {record_path}")
    record = json.loads(record_path.read_text(encoding="utf-8"))
    if record.get("ok") is not True or record.get("cleanup_ok") is not True:
        sys.exit(f"CLI smoke record is not ok/clean: {platform}: {record.get('error', '')}")
    if record.get("error"):
        sys.exit(f"CLI smoke record carries an error: {platform}: {record['error']}")
    if record.get("platform") != platform or str(record.get("version", "")) != version:
        sys.exit(f"CLI smoke record identity/version mismatch: {platform}")
    if str(record.get("binary_sha256", "")).lower() != sha256(expected_binary[platform]):
        sys.exit(f"CLI smoke record tested a different binary: {platform}")
    expected_wheel = out / wheel_asset
    if record.get("wheel") != wheel_asset:
        sys.exit(f"CLI smoke record wheel name mismatch: {platform}: {record.get('wheel')!r} != {wheel_asset!r}")
    if str(record.get("wheel_sha256", "")).lower() != sha256(expected_wheel):
        sys.exit(f"CLI smoke record tested a different wheel: {platform}")
    if not record.get("checks") and platform == "linux":
        sys.exit("Linux CLI smoke record has no completed checks")
    if platform == "windows":
        server = out / "flashserver-windows-amd64.exe"
        if str(record.get("server_sha256", "")).lower() != sha256(server):
            sys.exit("Windows CLI smoke record tested a different flashserver binary")
        if int(record.get("guest_exit", 1)) != 0:
            sys.exit("Windows CLI smoke guest did not exit successfully")
    xml_path = root / "test-reports" / f"cli-install-matrix-{platform}.xml"
    if not xml_path.is_file():
        sys.exit(f"missing CLI install matrix report: {xml_path}")
    xml_root = ET.parse(xml_path).getroot()
    suites = [xml_root] if xml_root.tag == "testsuite" else list(xml_root.findall("testsuite"))
    totals = {
        key: sum(int(suite.get(key, "0") or 0) for suite in suites)
        for key in ("tests", "failures", "errors", "skipped")
    }
    if totals["tests"] <= 0 or totals["failures"] or totals["errors"] or totals["skipped"]:
        sys.exit(f"CLI install matrix is not strict/green: {platform}: {totals}")
PY
fi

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
# Normalize the binary-mode marker some sha256sum builds emit (`hash *name`).
sed -i -E 's/^([0-9a-fA-F]{64}) \*/\1  /' "$STAGE/sha256sums.txt"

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
      git -C "$ROOT" tag -a "$TAG" "$head" -F "$NOTES_FILE" --cleanup=verbatim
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
  local remote_assets f name size digest row remote_size remote_digest local_size local_digest
  if [ -n "$NOTES_FILE" ]; then
    notes_args=(--notes-file "$NOTES_FILE")
  else
    notes_args=(--notes "$NOTES_BODY")
  fi
  if command -v gh >/dev/null 2>&1; then
    echo "GitHub: gh release ${TAG} ..."
    if gh release view "$TAG" >/dev/null 2>&1; then
      remote_assets="$(gh release view "$TAG" --json assets \
        --jq '.assets[] | [.name, (.size | tostring), (.digest // "")] | @tsv')" \
        || { echo "error: cannot list existing GitHub release assets" >&2; return 1; }
      for f in "${ASSETS[@]}"; do
        name="$(basename "$f")"
        local_size="$(wc -c < "$f" | tr -d '[:space:]')"
        local_digest="$(sha256_file "$f")"
        row="$(printf '%s\n' "$remote_assets" | awk -F '\t' -v name="$name" '$1 == name { print; exit }')"
        if [ -n "$row" ]; then
          remote_size="$(printf '%s' "$row" | cut -f2)"
          remote_digest="$(printf '%s' "$row" | cut -f3)"
          if [ "$remote_size" != "$local_size" ] || { [ -n "$remote_digest" ] && [ "$remote_digest" != "$local_digest" ]; }; then
            echo "error: GitHub asset ${name} differs from the staged artifact; refusing to overwrite published history" >&2
            return 1
          fi
          echo "  [ok] github <= ${name} (already present)"
          continue
        fi
        gh release upload "$TAG" "$f" \
          || { echo "error: gh release upload failed for $TAG asset $name" >&2; return 1; }
      done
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
    if [ "$ALLOW_SINGLE_HOST" = "1" ]; then
      echo "[i] GitHub credential unavailable; skipped by explicit --allow-single-host"
      return 0
    fi
    echo "error: GitHub credential unavailable (install/authenticate gh or set GITHUB_TOKEN)" >&2
    return 1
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
    if [ "$ALLOW_SINGLE_HOST" = "1" ]; then
      echo "[i] GITEE_TOKEN unset; skipped by explicit --allow-single-host"
      return 0
    fi
    echo "error: GITEE_TOKEN unset; full release requires both GitHub and Gitee credentials" >&2
    return 1
  fi
  case "${GITEE_TOKEN}" in
    ghp_*|github_pat_*)
      echo "error: GITEE_TOKEN looks like a GitHub token; use a Gitee personal access token" >&2
      return 1 ;;
  esac
  local api="https://gitee.com/api/v5/repos/${GITEE_REPO}"
  local sha
  sha="$(git -C "$ROOT" rev-parse "refs/tags/$TAG")"

  echo "Gitee: planning dynamic retention for ${TAG} ..."
  local github_token="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
  if [ -z "$github_token" ] && command -v gh >/dev/null 2>&1; then
    github_token="$(gh auth token 2>/dev/null || true)"
  fi
  local gitee_cache="${FLASHCLI_RELEASE_CACHE:-}"
  if [ -z "$gitee_cache" ]; then
    gitee_cache="$("$PY_BIN" -c 'import pathlib,sys; sys.path.insert(0,sys.argv[2]); from release_session import default_cache_root; print(default_cache_root(pathlib.Path(sys.argv[1])))' "$ROOT" "$ROOT/scripts")" \
      || { echo "error: cannot resolve the release cache" >&2; return 1; }
  fi
  FLASHCLI_RELEASE_CACHE="$gitee_cache" GITHUB_TOKEN="$github_token" \
    "$PY_BIN" "$ROOT/scripts/gitee_release_policy.py" \
    --repo "$GITEE_REPO" --github-repo "$GH_REPO" \
    --current-tag "$TAG" --assets-dir "$STAGE" \
    || { echo "error: Gitee retention preflight failed" >&2; return 1; }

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

  local existing
  existing="$("$PY_BIN" "$ROOT/scripts/gitee_release_policy.py" list-attachments \
    --repo "$GITEE_REPO" --release-id "$rid")" \
    || { echo "error: cannot list existing Gitee attachments" >&2; return 1; }
  local f name size existing_size
  for f in "${ASSETS[@]}"; do
    name="$(basename "$f")"
    size="$(wc -c < "$f" | tr -d '[:space:]')"
    existing_size="$(printf '%s\n' "$existing" | awk -F '\t' -v name="$name" '$1 == name { print $2; exit }')"
    if [ -n "$existing_size" ]; then
      if [ "$existing_size" = "$size" ]; then
        echo "  [ok] gitee <= ${name} (already present)"
        continue
      fi
      echo "error: Gitee attachment ${name} has size ${existing_size}, expected ${size}; refusing to overwrite published history" >&2
      return 1
    fi
    resp="$(curl -sS -w $'\n%{http_code}' -X POST "${api}/releases/${rid}/attach_files" \
      -F "access_token=${GITEE_TOKEN}" -F "file=@${f}")"
    code="$(printf '%s' "$resp" | tail -n1)"
    if [ "$code" = "201" ] || [ "$code" = "200" ]; then
      echo "  [ok] gitee <= ${name}"
      existing="${existing}"$'\n'"${name}"$'\t'"${size}"
    else
      echo "error: Gitee upload failed for ${name} (HTTP ${code}): $(printf '%s' "$resp" | sed '$d')" >&2
      return 1
    fi
  done
  "$PY_BIN" "$ROOT/scripts/gitee_release_policy.py" verify-attachments \
    --repo "$GITEE_REPO" --release-id "$rid" --assets-dir "$STAGE" \
    || { echo "error: Gitee current release verification failed" >&2; return 1; }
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
  echo "    publish: GITHUB_TOKEN=... GITEE_TOKEN=... bash scripts/release_go.sh --upload --no-build"
  echo "    (or: gh auth login; GITEE_TOKEN=<gitee-token> bash scripts/release_go.sh --upload --no-build)"
fi
