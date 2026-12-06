#!/bin/sh
# Install a flashcli Linux runtime or desktop package.
#
#   curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
#     | sudo sh -s -- --headless
#   curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
#     | sudo sh -s -- --desktop
#
# Options:
#   --headless              install flashserver-linux-<arch>.deb
#   --desktop               install flashcli-desktop-linux-<arch>.deb
#   --version V             release tag without the leading v
#   --base URL              asset base URL (wins over --version; default: latest GitHub release)
#   --package FILE          install a local .deb instead of downloading
#   --print-url             print the resolved package URL and exit (no install)
set -eu

MODE="headless"
VERSION=""
BASE="${FLASHCLI_RELEASE_BASE:-https://github.com/aodianyun/flashcli/releases/latest/download}"
BASE_EXPLICIT=""
[ -n "${FLASHCLI_RELEASE_BASE:-}" ] && BASE_EXPLICIT=1
PACKAGE=""
PRINT_URL=""

while [ $# -gt 0 ]; do
  case "$1" in
    --headless) MODE="headless"; shift ;;
    --desktop|--ui) MODE="desktop"; shift ;;
    --version) VERSION="$2"; shift 2 ;;
    --base) BASE="$2"; BASE_EXPLICIT=1; shift 2 ;;
    --package) PACKAGE="$2"; shift 2 ;;
    --print-url) PRINT_URL=1; shift ;;
    -h|--help)
      sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

if [ -n "$VERSION" ] && [ -z "$BASE_EXPLICIT" ]; then
  BASE="https://github.com/aodianyun/flashcli/releases/download/v${VERSION}"
fi

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ -n "$PRINT_URL" ]; then
  if [ "$MODE" = "desktop" ]; then
    echo "$BASE/flashcli-desktop-linux-${ARCH}.deb"
  else
    echo "$BASE/flashserver-linux-${ARCH}.deb"
  fi
  exit 0
fi

if [ "$(id -u)" != "0" ]; then
  echo "error: run as root (for example: sudo sh install_linux.sh --headless)" >&2
  exit 1
fi

if ! command -v apt-get >/dev/null 2>&1; then
  echo "error: this script supports Debian/Ubuntu (apt-get) only" >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

if [ -z "$PACKAGE" ]; then
  if [ "$MODE" = "desktop" ]; then
    NAME="flashcli-desktop-linux-${ARCH}.deb"
  else
    NAME="flashserver-linux-${ARCH}.deb"
  fi
  PACKAGE="$work/$NAME"
  echo "Downloading $BASE/$NAME"
  curl -fsSL "$BASE/$NAME" -o "$PACKAGE"
  curl -fsSL "$BASE/sha256sums.txt" -o "$work/sha256sums.txt"
  ( cd "$work" && grep "  $NAME$" sha256sums.txt >"$NAME.sha256" )
  if command -v sha256sum >/dev/null 2>&1; then
    ( cd "$work" && sha256sum -c "$NAME.sha256" )
  else
    ( cd "$work" && shasum -a 256 -c "$NAME.sha256" )
  fi
fi

echo "Installing $PACKAGE"
apt-get install -y "$PACKAGE"
if [ "$MODE" = "desktop" ]; then
  echo "Installed flashcli Desktop. Open it from the application menu."
else
  echo "Installed the shared flashserver runtime."
  echo "Check: systemctl status flashserver flashserver-agent"
  echo "Health: curl http://127.0.0.1:8790/health"
fi
