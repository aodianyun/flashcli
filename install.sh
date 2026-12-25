#!/bin/sh
# flashcli standalone installer — installs the Go host binary (`flashcli`).
#
# Default: download release assets (flashcli-<os>-<arch> + sha256sums.txt).
#   -> requires only curl/wget + a sha256 tool (+ ca-certificates). No Go.
# Source:  pass --from-source (or --source-dir DIR) to clone + build with Go.
#   -> requires git + Go (auto-installed when possible).
# Missing system tools are detected and installed via the OS package manager
# (apt/dnf/yum/apk/zypper) when running as root; otherwise it prints hints.
# Installs one root directory (bin/ + data), creates only the standalone PATH
# entry, and writes <home>/install.env for bundle venvs.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install.sh | sh
#   curl -fsSL https://gitee.com/aodiansoft/flashcli/raw/main/install.sh | sh -s -- --mirror
#   ./install.sh                       # release
#   ./install.sh --from-source --branch dev   # update ~/.flashcli/src + rebuild
#   ./install.sh --source-dir DIR --update-source
#   ./install.sh --version 1.2.3 --dir /usr/local/flashcli --home /data/flashcli
#
# Env: FLASHCLI_INSTALL_REPO, FLASHCLI_INSTALL_REF, FLASHCLI_GO_VERSION,
#      FLASHCLI_GO_INSTALL_DIR, FLASHCLI_SOURCE_DIR, FLASHCLI_CLONE_DIR,
#      FLASHCLI_GO_RELEASE_BASE (local/mirror asset root for releases),
#      FLASHCLI_HOME, FLASHCLI_SKIP_APT_OS_PACKAGES=1, PIP_INDEX_URL, HF_ENDPOINT
set -eu

REPO_GITHUB="https://github.com/aodianyun/flashcli.git"
REPO_GITEE="https://gitee.com/aodiansoft/flashcli.git"
REPO="${FLASHCLI_INSTALL_REPO:-$REPO_GITHUB}"
REF="${FLASHCLI_INSTALL_REF:-main}"
VERSION="${FLASHCLI_GO_VERSION:-}"
SOURCE_DIR="${FLASHCLI_SOURCE_DIR:-}"
SOURCE_UPDATE="${FLASHCLI_SOURCE_UPDATE:-}"
SOURCE_EXPLICIT=0
HOME_DIR="${FLASHCLI_INSTALL_HOME:-${FLASHCLI_HOME:-}}"
FLASHCLI_HOME="${FLASHCLI_HOME:-$HOME/.flashcli}"
CLONE_DIR="${FLASHCLI_CLONE_DIR:-$FLASHCLI_HOME/src}"
INSTALL_DIR="${FLASHCLI_GO_INSTALL_DIR:-}"
BIN_DIR=""
WHEEL_USED=""
MIRROR=0
REMOVE_MIRROR_ENV=0
FROM_SOURCE=0
APT_DISABLED=0

# Mirror endpoints (defaults mirror flashcli_bundle.runtime.mirror).
MIRROR_PIP_INDEX_URL="https://mirrors.aliyun.com/pypi/simple/"
MIRROR_PIP_TRUSTED_HOST="mirrors.aliyun.com"
MIRROR_HF_ENDPOINT="https://hf-mirror.com"
DEFAULT_GIT_PROXY_PREFIX="https://gh-proxy.com/"
PIP_MIRROR_CHOICE="${FLASHCLI_PIP_MIRROR:-}"
PIP_MIRROR_PROBE="${FLASHCLI_PIP_MIRROR_PROBE:-0}"
case "${FLASHCLI_USE_MIRROR:-0}" in 1|true|yes|on) MIRROR=1 ;; esac

info() { printf '[i] %s\n' "$*"; }
warn() { printf '[!] %s\n' "$*" >&2; }
die()  { printf 'error: %s\n' "$*" >&2; exit 1; }
have_cmd() { command -v "$1" >/dev/null 2>&1; }

set_pip_mirror() {
  case "$1" in
    tuna)    MIRROR_PIP_INDEX_URL="https://pypi.tuna.tsinghua.edu.cn/simple/";          MIRROR_PIP_TRUSTED_HOST="pypi.tuna.tsinghua.edu.cn" ;;
    aliyun)  MIRROR_PIP_INDEX_URL="https://mirrors.aliyun.com/pypi/simple/";            MIRROR_PIP_TRUSTED_HOST="mirrors.aliyun.com" ;;
    tencent) MIRROR_PIP_INDEX_URL="https://mirrors.cloud.tencent.com/pypi/simple/";     MIRROR_PIP_TRUSTED_HOST="mirrors.cloud.tencent.com" ;;
    ustc)    MIRROR_PIP_INDEX_URL="https://mirrors.ustc.edu.cn/pypi/web/simple/";       MIRROR_PIP_TRUSTED_HOST="mirrors.ustc.edu.cn" ;;
    huawei)  MIRROR_PIP_INDEX_URL="https://mirrors.huaweicloud.com/repository/pypi/simple/"; MIRROR_PIP_TRUSTED_HOST="mirrors.huaweicloud.com" ;;
    pypi)    MIRROR_PIP_INDEX_URL="https://pypi.org/simple/";                           MIRROR_PIP_TRUSTED_HOST="pypi.org" ;;
    *) warn "unknown --pip-mirror $1 (tuna|aliyun|tencent|ustc|huawei|pypi)"; return 1 ;;
  esac
  return 0
}

probe_pip_mirror() {
  have_cmd curl || return 0
  _best=""; _best_speed=0
  for _label in aliyun tuna tencent ustc huawei; do
    set_pip_mirror "$_label" || continue
    _sp="$(curl -sS -o /dev/null -w '%{speed_download}' --max-time 10 "${MIRROR_PIP_INDEX_URL}numpy/" 2>/dev/null || echo 0)"
    _sp="${_sp%%.*}"; [ -z "$_sp" ] && _sp=0
    if [ "$_sp" -gt "$_best_speed" ]; then _best_speed="$_sp"; _best="$_label"; fi
  done
  [ -n "$_best" ] && set_pip_mirror "$_best" || true
  [ -n "$_best" ] && info "pip mirror probe → ${_best} (${_best_speed} B/s)"
  return 0
}

apply_mirror_endpoints() {
  [ "$MIRROR" = 1 ] || return 0
  [ -n "$PIP_MIRROR_CHOICE" ] && set_pip_mirror "$PIP_MIRROR_CHOICE" || true
  case "${PIP_MIRROR_PROBE:-0}" in 1|true|yes|on) [ -z "$PIP_MIRROR_CHOICE" ] && probe_pip_mirror ;; esac
  export PIP_INDEX_URL="${PIP_INDEX_URL:-$MIRROR_PIP_INDEX_URL}"
  export PIP_TRUSTED_HOST="${PIP_TRUSTED_HOST:-$MIRROR_PIP_TRUSTED_HOST}"
  export HF_ENDPOINT="${HF_ENDPOINT:-$MIRROR_HF_ENDPOINT}"
  export FLASHCLI_PREFER_HF_MIRROR=1
  export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
  export GOSUMDB="${GOSUMDB:-sum.golang.google.cn}"
  case "${FLASHCLI_GIT_PROXY:-}" in
    0|false|no|off) ;;
    *) export FLASHCLI_GIT_PROXY="${FLASHCLI_GIT_PROXY:-$DEFAULT_GIT_PROXY_PREFIX}" ;;
  esac
  info "mirror: PIP_INDEX_URL=${PIP_INDEX_URL}"
  info "mirror: HF_ENDPOINT=${HF_ENDPOINT}"
  info "mirror: GOPROXY=${GOPROXY}"
  [ -n "${FLASHCLI_GIT_PROXY:-}" ] && info "mirror: FLASHCLI_GIT_PROXY=${FLASHCLI_GIT_PROXY}"
  return 0
}

usage() {
  if [ -f "$0" ]; then sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'; else
    echo "usage: install.sh [--mirror|--gitee] [--github] [--no-mirror] [--pip-mirror NAME] [--pip-probe] [--from-source] [--ref REF|--branch REF] [--version V] [--dir DIR] [--home DIR] [--source-dir DIR] [--update-source|--no-update-source]"
  fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --mirror|--gitee) MIRROR=1; shift ;;
    --github|--global|--no-mirror) MIRROR=0; REMOVE_MIRROR_ENV=1; shift ;;
    --pip-mirror|--pypi-mirror) PIP_MIRROR_CHOICE="$2"; MIRROR=1; shift 2 ;;
    --pip-probe) PIP_MIRROR_PROBE=1; shift ;;
    --ref|--branch) REF="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --dir) INSTALL_DIR="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; shift 2 ;;
    --home|--home-dir) HOME_DIR="$2"; shift 2 ;;
    --from-source|--source) FROM_SOURCE=1; shift ;;
    --source-dir) FROM_SOURCE=1; SOURCE_DIR="$2"; SOURCE_EXPLICIT=1; shift 2 ;;
    --update-source|--update) SOURCE_UPDATE=1; shift ;;
    --no-update-source) SOURCE_UPDATE=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done
[ -n "$SOURCE_DIR" ] && FROM_SOURCE=1
# Default: update the installer-managed clone ($FLASHCLI_HOME/src) on every
# --from-source run; an explicit --source-dir is left alone unless
# --update-source is passed (protects developer workspaces).
if [ -z "$SOURCE_UPDATE" ]; then
  if [ "$SOURCE_EXPLICIT" = 1 ]; then SOURCE_UPDATE=0; else SOURCE_UPDATE=1; fi
fi

if [ "$MIRROR" = 1 ]; then
  REPO="${FLASHCLI_INSTALL_REPO:-$REPO_GITEE}"
  apply_mirror_endpoints
fi

if [ -z "$INSTALL_DIR" ]; then
  INSTALL_DIR="$HOME/.flashcli"
fi
if [ -z "$HOME_DIR" ]; then
  HOME_DIR="$INSTALL_DIR"
fi
mkdir -p "$INSTALL_DIR" "$HOME_DIR"
INSTALL_DIR="$(cd "$INSTALL_DIR" && pwd -P)"
HOME_DIR="$(cd "$HOME_DIR" && pwd -P)"
_user_home="$(cd "$HOME" 2>/dev/null && pwd -P || printf '%s' "$HOME")"
for _chosen in "$INSTALL_DIR" "$HOME_DIR"; do
  case "$_chosen" in
    /|/bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/srv|/sys|/tmp|/usr|/usr/bin|/usr/lib|/usr/local|/usr/local/bin|/usr/sbin|/var|/var/lib|/var/tmp)
      die "refusing unsafe standalone install path: $_chosen (choose a dedicated directory such as ~/.flashcli or /opt/flashcli)" ;;
  esac
  if [ "$_chosen" = "$_user_home" ]; then
    die "refusing to install flashcli directly into the user home directory; choose a dedicated directory"
  fi
  case "$_user_home/" in
    "$_chosen"/*) die "refusing an install path that contains the user home directory: $_chosen" ;;
  esac
done
if [ "$HOME_DIR" != "$INSTALL_DIR" ]; then
  case "$INSTALL_DIR/" in
    "$HOME_DIR"/*) die "the standalone data home must not contain the install root: $HOME_DIR" ;;
  esac
fi
BIN_DIR="$INSTALL_DIR/bin"
mkdir -p "$BIN_DIR"

# ---- OS package auto-install (mirrors the legacy installer) ----------------
_apt_backup_once() {
  [ -f /etc/apt/sources.list ] && [ ! -f /etc/apt/sources.list.flashcli-bak ] \
    && cp -a /etc/apt/sources.list /etc/apt/sources.list.flashcli-bak 2>/dev/null || true
}
_apt_rewrite() {
  _f="$1"; [ -f "$_f" ] || return 0
  sed -i \
    -e 's|https\?://archive\.ubuntu\.com/ubuntu/|https://mirrors.aliyun.com/ubuntu/|g' \
    -e 's|https\?://security\.ubuntu\.com/ubuntu/|https://mirrors.aliyun.com/ubuntu/|g' \
    -e 's|https\?://deb\.debian\.org/debian/|https://mirrors.aliyun.com/debian/|g' \
    -e 's|https\?://security\.debian\.org/debian-security/|https://mirrors.aliyun.com/debian-security/|g' \
    "$_f" 2>/dev/null || true
}
apply_apt_mirror() {
  [ "$MIRROR" = 1 ] || return 0
  have_cmd apt-get || return 0
  _apt_backup_once
  info "mirror: switching apt sources -> mirrors.aliyun.com"
  for _f in /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
    _apt_rewrite "$_f"
  done
}
install_os_packages() {
  [ $# -gt 0 ] || return 1
  [ "$(id -u 2>/dev/null || echo 1)" -eq 0 ] || return 1
  case "${FLASHCLI_SKIP_APT_OS_PACKAGES:-0}" in 1|true|yes|on) return 1 ;; esac
  [ "$APT_DISABLED" = 1 ] && return 1
  apply_apt_mirror
  if have_cmd apt-get; then
    info "installing OS packages (apt): $*"
    apt-get update -qq 2>/dev/null || true
    apt-get install -y "$@" && return 0
    APT_DISABLED=1; return 1
  fi
  if have_cmd dnf; then info "installing OS packages (dnf): $*"; dnf install -y "$@" && return 0; fi
  if have_cmd yum; then info "installing OS packages (yum): $*"; yum install -y "$@" && return 0; fi
  if have_cmd apk; then info "installing OS packages (apk): $*"; apk add --no-cache "$@" && return 0; fi
  if have_cmd zypper; then info "installing OS packages (zypper): $*"; zypper --non-interactive install "$@" && return 0; fi
  return 1
}
tool_hint() {
  printf '  Debian/Ubuntu: apt install -y %s\n  RHEL/Fedora:   dnf install -y %s\n  Alpine:        apk add %s\n' "$1" "$1" "$1" >&2
}

ensure_download_tool() {
  have_cmd curl && { DL=curl; return 0; }
  have_cmd wget && { DL=wget; return 0; }
  warn "curl/wget not found — installing ..."
  install_os_packages curl || install_os_packages wget || true
  have_cmd curl && { DL=curl; return 0; }
  have_cmd wget && { DL=wget; return 0; }
  die "curl or wget is required"; tool_hint curl
}
fetch() {
  if [ "$DL" = curl ]; then curl -fsSL "$1" -o "$2"; else wget -qO "$2" "$1"; fi
}
# fetch_retry URL DEST [TRIES] — retry transient transfer failures
# (curl 18/28/56, wget connection resets) instead of reporting them as 404.
fetch_retry() {
  _url="$1"; _dest="$2"; _tries="${3:-3}"; _n=1
  while [ "$_n" -le "$_tries" ]; do
    rm -f "$_dest"
    if fetch "$_url" "$_dest"; then return 0; else _rc=$?; fi
    warn "download failed (attempt ${_n}/${_tries}, exit ${_rc}): ${_url}"
    _n=$((_n + 1))
    [ "$_n" -le "$_tries" ] && sleep 3
  done
  return 1
}
ensure_sha256_tool() {
  have_cmd sha256sum && { SHA=sha256sum; return 0; }
  have_cmd shasum && { SHA="shasum -a 256"; return 0; }
  warn "sha256 tool not found — installing coreutils ..."
  install_os_packages coreutils || true
  have_cmd sha256sum && { SHA=sha256sum; return 0; }
  have_cmd shasum && { SHA="shasum -a 256"; return 0; }
  die "need sha256sum or shasum to verify downloads"; tool_hint coreutils
}
ensure_git() {
  have_cmd git && return 0
  warn "git not found — installing ..."
  install_os_packages git || true
  have_cmd git || { die "git is required for --from-source"; tool_hint git; }
}
# go_version_ok: Go >= 1.24 (go.mod requires it).
go_version_ok() {
  have_cmd go || return 1
  v="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
  [ -n "$v" ] || return 1
  major="$(printf '%s' "$v" | cut -d. -f1)"
  minor="$(printf '%s' "$v" | cut -d. -f2)"
  [ "$major" -gt 1 ] 2>/dev/null && return 0
  [ "$major" -eq 1 ] 2>/dev/null && [ "$minor" -ge 24 ] 2>/dev/null
}
ensure_go() {
  go_version_ok && return 0
  dest="${FLASHCLI_GO_ROOT:-$HOME/.local}"
  if [ -x "$dest/go/bin/go" ] && PATH="$dest/go/bin:$PATH" go_version_ok; then
    export PATH="$dest/go/bin:$PATH"
    info "using Go $(go env GOVERSION) from $dest/go"
    return 0
  fi
  if have_cmd go; then
    warn "Go $(go env GOVERSION 2>/dev/null) is older than 1.24 — provisioning Go 1.24"
  else
    warn "Go not found — installing ..."
  fi
  # Prefer the pinned release tarball: distro packages often ship < 1.24 and
  # with an unreachable proxy.golang.org the auto toolchain download fails.
  gover="${FLASHCLI_GO_TOOLCHAIN_VERSION:-1.24.0}"
  dest="${FLASHCLI_GO_ROOT:-$HOME/.local}"; mkdir -p "$dest"
  if [ "$MIRROR" = 1 ]; then gbase="https://mirrors.aliyun.com/golang"; else gbase="https://go.dev/dl"; fi
  if ensure_download_tool; then
    tgz="$dest/go${gover}.linux-${goarch}.tar.gz"
    info "downloading Go ${gover} -> $dest"
    if fetch "${gbase}/go${gover}.linux-${goarch}.tar.gz" "$tgz"; then
      rm -rf "$dest/go"
      tar -C "$dest" -xzf "$tgz" && rm -f "$tgz"
      export PATH="$dest/go/bin:$PATH"
    else
      warn "failed to download Go ${gover} from ${gbase}; trying the OS package manager"
    fi
  fi
  if ! go_version_ok; then
    install_os_packages golang-go || install_os_packages golang || true
  fi
  go_version_ok || die "Go >= 1.24 is required; install Go 1.24 and re-run (or set FLASHCLI_GO_ROOT)"
}

raw_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$raw_os" in
  mingw*|msys*|cygwin*) os=windows ;;
  *) os="$raw_os" ;;
esac
arch="$(uname -m)"
case "$arch" in x86_64|amd64) goarch=amd64 ;; aarch64|arm64) goarch=arm64 ;; *) die "unsupported arch: $arch" ;; esac
bin_name=flashcli
asset="flashcli-${os}-${goarch}"
if [ "$os" = "windows" ]; then
  bin_name=flashcli.exe
  asset="${asset}.exe"
fi

SOURCE_USED=""

# Update an existing clean git checkout to the requested ref. Dirty trees are
# left untouched so local work is never destroyed.
update_source() {
  [ -d "$SOURCE_DIR/.git" ] || return 0
  if [ -n "$(git -C "$SOURCE_DIR" status --porcelain 2>/dev/null)" ]; then
    warn "source tree has local changes; not updating: $SOURCE_DIR"
    return 0
  fi
  info "updating $SOURCE_DIR (ref $REF)"
  if ! git -C "$SOURCE_DIR" fetch --depth 1 "$REPO" "$REF" >/dev/null 2>&1; then
    warn "could not fetch $REF from $REPO; building the existing checkout"
    return 0
  fi
  git -C "$SOURCE_DIR" checkout -q "$REF" 2>/dev/null || git -C "$SOURCE_DIR" checkout -q -B "$REF" FETCH_HEAD
  git -C "$SOURCE_DIR" reset --hard FETCH_HEAD >/dev/null 2>&1 || true
}

install_source() {
  ensure_git
  if [ -z "$SOURCE_DIR" ]; then
    SOURCE_DIR="$CLONE_DIR"
    if [ ! -f "$SOURCE_DIR/scripts/build_go.sh" ]; then
      mkdir -p "$(dirname "$SOURCE_DIR")"
      info "cloning $REPO (ref $REF) -> $SOURCE_DIR"
      git clone --depth 1 --branch "$REF" "$REPO" "$SOURCE_DIR" 2>/dev/null || git clone "$REPO" "$SOURCE_DIR"
    else
      [ "$SOURCE_UPDATE" = 1 ] && update_source
    fi
  elif [ "$SOURCE_UPDATE" = 1 ]; then
    update_source
  fi
  [ -f "$SOURCE_DIR/scripts/build_go.sh" ] || die "not a flashcli source checkout: $SOURCE_DIR"
  ensure_go
  export GOTOOLCHAIN=local
  info "building flashcli from $SOURCE_DIR"
  ( cd "$SOURCE_DIR" && bash scripts/build_go.sh >/dev/null )
  [ -f "$SOURCE_DIR/dist/go/$asset" ] || die "build did not produce $SOURCE_DIR/dist/go/$asset"
  install -m 0755 "$SOURCE_DIR/dist/go/$asset" "$BIN_DIR/$bin_name"
  SOURCE_USED="$SOURCE_DIR"
  info "installed $BIN_DIR/$bin_name (built from $SOURCE_USED)"
}

install_release() {
  ensure_download_tool
  ensure_sha256_tool
  # Primary host (from $REPO) plus the alternate host as a transfer fallback:
  # a reachable probe does not guarantee a clean asset download (transient resets).
  GH_BASE="${FLASHCLI_GO_RELEASE_BASE:-https://github.com/aodianyun/flashcli/releases/download}"
  GH_API="https://api.github.com/repos/aodianyun/flashcli/releases/latest"
  GY_BASE="${FLASHCLI_GO_RELEASE_BASE:-https://gitee.com/aodiansoft/flashcli/releases/download}"
  GY_API="https://gitee.com/api/v5/repos/aodiansoft/flashcli/releases/latest"
  case "$REPO" in
    *gitee*) base="$GY_BASE"; api="$GY_API"; alt_base="$GH_BASE"; alt_api="$GH_API" ;;
    *)       base="$GH_BASE"; api="$GH_API"; alt_base="$GY_BASE"; alt_api="$GY_API" ;;
  esac
  if [ -z "$VERSION" ]; then
    tmpj="$(mktemp)"
    fetch_retry "$api" "$tmpj" 2 || fetch_retry "$alt_api" "$tmpj" 2 || {
      rm -f "$tmpj"
      die "no release found for $REPO (and no --version). Publish the release for this source, or re-run with --from-source."
    }
    VERSION="$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"v\{0,1\}\([^"]*\)".*/\1/p' "$tmpj" | head -1)"
    rm -f "$tmpj"
  fi
  [ -n "$VERSION" ] || die "could not resolve a release version (pass --version or use --from-source)"
  info "installing flashcli $VERSION from release assets"
  release_asset="${asset}"
  tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
  fetch_retry "${base}/v${VERSION}/${release_asset}" "$tmp/$release_asset" 3 \
    || { warn "falling back to alternate release host: ${alt_base}"; \
         fetch_retry "${alt_base}/v${VERSION}/${release_asset}" "$tmp/$release_asset" 3; } \
    || die "could not download release asset ${release_asset} (tried ${base} and ${alt_base}; publish it for this source, or use --from-source)"
  fetch_retry "${base}/v${VERSION}/sha256sums.txt" "$tmp/sha256sums.txt" 3 \
    || { warn "falling back to alternate release host: ${alt_base}"; \
         fetch_retry "${alt_base}/v${VERSION}/sha256sums.txt" "$tmp/sha256sums.txt" 3; } \
    || die "could not download sha256sums.txt (tried ${base} and ${alt_base})"
  want="$(awk -v a="$release_asset" '$2==a || $2=="*"a {print $1}' "$tmp/sha256sums.txt" | head -1)"
  [ -n "$want" ] || die "$release_asset not listed in sha256sums.txt"
  have="$($SHA "$tmp/$release_asset" | awk '{print $1}')"
  [ "$have" = "$want" ] || die "checksum mismatch for $release_asset (have $have, want $want)"
  # The bundle package has its own version (not the host version). Find the
  # wheel by its checksum-manifest entry; old releases without one fall back
  # to the previous install.env git source behavior.
  wheel_name="$(awk '{name=$2; sub(/^\*/, "", name); if (name ~ /^flashcli_bundle-.*\.whl$/) print name}' "$tmp/sha256sums.txt" | tail -1)"
  if [ -n "$wheel_name" ]; then
    wheel_want="$(awk -v a="$wheel_name" '{name=$2; sub(/^\*/, "", name); if (name==a) print $1}' "$tmp/sha256sums.txt" | head -1)"
    [ -n "$wheel_want" ] || die "$wheel_name not listed in sha256sums.txt"
    fetch_retry "${base}/v${VERSION}/${wheel_name}" "$tmp/$wheel_name" 3 \
      || { warn "falling back to alternate release host: ${alt_base}"; \
           fetch_retry "${alt_base}/v${VERSION}/${wheel_name}" "$tmp/$wheel_name" 3; } \
      || die "could not download ${wheel_name} (tried ${base} and ${alt_base})"
    wheel_have="$($SHA "$tmp/$wheel_name" | awk '{print $1}')"
    [ "$wheel_have" = "$wheel_want" ] || die "checksum mismatch for $wheel_name (have $wheel_have, want $wheel_want)"
  fi
  tmpbin="$BIN_DIR/.flashcli.new.$$"
  install -m 0755 "$tmp/$release_asset" "$tmpbin" && mv -f "$tmpbin" "$BIN_DIR/$bin_name"
  if [ -n "$wheel_name" ]; then
    install -m 0644 "$tmp/$wheel_name" "$BIN_DIR/$wheel_name"
    WHEEL_USED="$wheel_name"
  fi
  # Keep exactly the wheel this installation just put in place. A legacy
  # release without a wheel also drops stale wheels so git fallback applies.
  for old_wheel in "$BIN_DIR"/flashcli_bundle-*.whl; do
    [ -e "$old_wheel" ] || continue
    [ -n "$WHEEL_USED" ] && [ "$old_wheel" = "$BIN_DIR/$WHEEL_USED" ] && continue
    rm -f "$old_wheel"
  done
  info "installed $BIN_DIR/$bin_name ($VERSION)"
  if [ -n "$WHEEL_USED" ]; then
    info "installed $BIN_DIR/$WHEEL_USED"
  else
    info "release $VERSION has no flashcli_bundle wheel; using git/install.env fallback"
  fi
}

if [ "$FROM_SOURCE" = 1 ]; then install_source; else install_release; fi

home="$HOME_DIR"
mkdir -p "$home" 2>/dev/null || true
had_old_env=0
[ -f "$HOME/.flashcli/install.env" ] && had_old_env=1
[ -f "$home/install.env" ] && had_old_env=1
{
  if [ -n "$SOURCE_USED" ] && [ -f "$SOURCE_USED/flashcli-bundle/pyproject.toml" ]; then
    echo "FLASHCLI_BUNDLE_PIP_SPEC=$SOURCE_USED/flashcli-bundle[infer]"
    if [ -d "$SOURCE_USED/.git" ]; then
      echo "FLASHCLI_INSTALL_COMMIT=$(git -C "$SOURCE_USED" rev-parse --short HEAD 2>/dev/null || true)"
    fi
  else
    echo "FLASHCLI_INSTALL_REPO=$REPO"
    # Pin the bundle protocol to the published tag, not a moving branch, so a
    # released host never installs unreleased flashcli-bundle code into its venv.
    if [ -n "${VERSION:-}" ]; then
      echo "FLASHCLI_INSTALL_REF=v${VERSION}"
    else
      echo "FLASHCLI_INSTALL_REF=$REF"
    fi
  fi
} > "$home/install.env"
info "Wrote $home/install.env"

if [ "$MIRROR" = 1 ]; then
  {
    echo "FLASHCLI_USE_MIRROR=1"
    echo "PIP_INDEX_URL=${PIP_INDEX_URL:-$MIRROR_PIP_INDEX_URL}"
    echo "PIP_TRUSTED_HOST=${PIP_TRUSTED_HOST:-$MIRROR_PIP_TRUSTED_HOST}"
    echo "HF_ENDPOINT=${HF_ENDPOINT:-$MIRROR_HF_ENDPOINT}"
    echo "FLASHCLI_PREFER_HF_MIRROR=1"
    echo "FLASHCLI_GIT_PROXY=${FLASHCLI_GIT_PROXY:-$DEFAULT_GIT_PROXY_PREFIX}"
  } > "$home/mirror.env"
  info "Wrote $home/mirror.env (run/serve use mirrors: pip/HF/GitHub)"
elif [ "$REMOVE_MIRROR_ENV" = 1 ]; then
  rm -f "$home/mirror.env"
  info "Removed $home/mirror.env (mirror mode disabled)"
fi

_json_escape() { printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'; }

write_standalone_marker() {
  [ -n "$VERSION" ] || VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$SOURCE_USED/pyproject.toml" 2>/dev/null | head -1 || true)"
  cat > "$BIN_DIR/.flashcli-standalone.json" <<EOF
{
  "schema": 1,
  "owner": "standalone",
  "version": "$(_json_escape "${VERSION:-}")",
  "install_root": "$(_json_escape "$INSTALL_DIR")",
  "home_dir": "$(_json_escape "$HOME_DIR")"
}
EOF
}

add_path_block() {
  _dir="$1"
  _shell="$(basename "${SHELL:-sh}")"
  if [ "$_shell" = "fish" ]; then
    _fishdir="$HOME/.config/fish"
    mkdir -p "$_fishdir"
    _f="$_fishdir/config.fish"
    if ! grep -Fqs "# >>> flashcli standalone PATH >>>" "$_f" 2>/dev/null; then
      printf '\n# >>> flashcli standalone PATH >>>\nfish_add_path "%s"\n# <<< flashcli standalone PATH <<<\n' "$_dir" >> "$_f"
    fi
    return
  fi
  for _f in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    if [ "$_f" != "$HOME/.profile" ] && [ ! -e "$_f" ]; then continue; fi
    if ! grep -Fqs "# >>> flashcli standalone PATH >>>" "$_f" 2>/dev/null; then
      printf '\n# >>> flashcli standalone PATH >>>\nexport PATH="%s:$PATH"\n# <<< flashcli standalone PATH <<<\n' "$_dir" >> "$_f"
    fi
  done
}

ensure_standalone_path() {
  _target="$BIN_DIR/$bin_name"
  _resolved="$(command -v "$bin_name" 2>/dev/null || true)"
  if [ -n "$_resolved" ]; then
    _real="$(readlink -f "$_resolved" 2>/dev/null || printf '%s' "$_resolved")"
    [ "$_real" = "$(readlink -f "$_target" 2>/dev/null || printf '%s' "$_target")" ] && return 0
  fi
  if [ "$(id -u 2>/dev/null || echo 1)" -eq 0 ]; then
    _link_dir=/usr/local/bin
  else
    _link_dir="$HOME/.local/bin"
  fi
  mkdir -p "$_link_dir"
  _link="$_link_dir/$bin_name"
  if [ "$_link" != "$_target" ]; then
    if [ -e "$_link" ] && [ ! -L "$_link" ]; then
      # Old standalone installs put the real binary directly in ~/.local/bin
      # (or /usr/local/bin for root) and wrote ~/.flashcli/install.env.
      if [ "$had_old_env" != 1 ]; then
        die "refusing to overwrite unknown file $_link; pass --dir to choose another root or move it manually"
      fi
      rm -f "$_link"
    fi
    ln -sfn "$_target" "$_link"
  fi
  _resolved="$(command -v "$bin_name" 2>/dev/null || true)"
  if [ -n "$_resolved" ]; then
    _real="$(readlink -f "$_resolved" 2>/dev/null || printf '%s' "$_resolved")"
    [ "$_real" = "$(readlink -f "$_target" 2>/dev/null || printf '%s' "$_target")" ] && return 0
  fi
  # The current PATH still resolves an older flashcli (typically the legacy
  # /usr/bin/flashcli). Put the standalone link directory first for new shells.
  add_path_block "$_link_dir"
  info "added $_link_dir to PATH for new shells (managed block); reopen your terminal"
}

write_standalone_marker
ensure_standalone_path
echo "[ok] flashcli -> $BIN_DIR/$bin_name"
echo "[i] data home: $HOME_DIR"
if [ -n "$WHEEL_USED" ]; then echo "[i] bundle wheel: $WHEEL_USED"; fi
