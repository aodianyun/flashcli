package setup

import (
	"context"
	"fmt"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

const wslIntelRuntimeOK = "FLASHCLI_INTEL_RUNTIME_OK"

// wslHostHasIntelGPU is replaced in unit tests so Windows-only hardware
// enumeration never runs on the Linux test profile.
var wslHostHasIntelGPU = func(ctx context.Context) bool {
	return gpu.HostShouldProvisionIntelWSL(ctx)
}

var wslIntelPackages = []string{
	"intel-gpu-compute",
	"intel-oneapi-compiler-dpcpp-cpp-runtime",
}

// ensureWSLIntelRuntime makes the FlashServer-owned WSL distribution ready
// for Intel GPU execution. It provisions the guest-side Level Zero/OpenCL
// driver and oneAPI SYCL runtime, then verifies that sycl-ls enumerates a
// Level Zero GPU. It is idempotent and runs on install, repair and upgrade.
func ensureWSLIntelRuntime(ctx context.Context, opts Options, i *installer) error {
	if !wslHostHasIntelGPU(ctx) {
		if i != nil {
			i.printf("No Intel-selected Windows GPU detected; WSL Intel runtime not required\n")
		}
		return nil
	}
	if opts.DryRun {
		if i != nil {
			i.printf("dry-run: configure Intel GPU runtime in WSL %s\n", opts.Distro)
		}
		return nil
	}
	out, err := wslRootCombinedOutputWithInstaller(ctx, opts, i, "sh", "-c", wslIntelProvisionScript())
	text := string(out)
	if err != nil {
		return fmt.Errorf("configure Intel GPU runtime in WSL %s: %w\n%s", opts.Distro, err, tailText(text, 16))
	}
	if !strings.Contains(text, wslIntelRuntimeOK) {
		return fmt.Errorf("configure Intel GPU runtime in WSL %s: verification marker missing\n%s", opts.Distro, tailText(text, 16))
	}
	if i != nil {
		i.printf("Intel GPU runtime configured in WSL %s\n", opts.Distro)
	}
	return nil
}

func tailText(text string, lines int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

// wslIntelProvisionScript is the guest-side provisioning script. It is
// idempotent: an already complete environment is verified and reused without
// touching apt; otherwise it installs/repairs the Intel client GPU compute
// runtime and oneAPI SYCL runtime from Intel's Ubuntu repositories.
func wslIntelProvisionScript() string {
	pkgs := strings.Join(wslIntelPackages, " ")
	var b strings.Builder
	b.WriteString(`set -eu
export DEBIAN_FRONTEND=noninteractive
APT_TMP="$(mktemp)"
trap 'rm -f "$APT_TMP"' EXIT
if [ ! -e /dev/dxg ] || [ ! -e /usr/lib/wsl/lib/libdxcore.so ]; then
  echo "WSL GPU bridge is unavailable (/dev/dxg or /usr/lib/wsl/lib/libdxcore.so missing); update WSL and the Windows Intel graphics driver" >&2
  exit 1
fi
. /etc/os-release
CODENAME="${VERSION_CODENAME:-noble}"
sycl_ls_path() {
  if command -v sycl-ls >/dev/null 2>&1; then
    command -v sycl-ls
    return 0
  fi
  for p in /opt/intel/oneapi/compiler/latest/bin/sycl-ls /opt/intel/oneapi/compiler/latest/linux/bin/sycl-ls /usr/local/bin/sycl-ls /usr/bin/sycl-ls; do
    if [ -x "$p" ]; then
      echo "$p"
      return 0
    fi
  done
  return 1
}
verify_runtime() {
  if ! ldconfig -p 2>/dev/null | grep -q 'libze_loader\.so\.1'; then
    echo "Level Zero loader libze_loader.so.1 is missing" >&2
    return 1
  fi
  if ! SYCL_LS="$(sycl_ls_path)"; then
    echo "sycl-ls is missing" >&2
    return 1
  fi
  OUT="$(ONEAPI_DEVICE_SELECTOR=level_zero:* "$SYCL_LS" 2>&1)" || {
    printf '%s\n' "$OUT" >&2
    return 1
  }
  if ! printf '%s\n' "$OUT" | grep -Eq '^\[level_zero(:gpu)?(:[0-9]+)?\]'; then
    printf 'sycl-ls did not report a Level Zero GPU:\n%s\n' "$OUT" >&2
    return 1
  fi
  return 0
}
NEEDS_INSTALL=0
for pkg in ` + pkgs + `; do
  if ! dpkg-query -W -f='${Status}' "$pkg" 2>/dev/null | grep -q 'install ok installed'; then
    NEEDS_INSTALL=1
    break
  fi
done
if [ "$NEEDS_INSTALL" -eq 0 ] && verify_runtime; then
  echo "Intel GPU runtime already configured"
  echo "` + wslIntelRuntimeOK + `"
  exit 0
fi
apt-get update
apt-get install -y ca-certificates curl gnupg
install -d -m 0755 /etc/apt/keyrings /usr/share/keyrings
if [ ! -s /etc/apt/keyrings/intel-graphics.gpg ]; then
  curl -fsSL https://repositories.intel.com/gpu/intel-graphics.key -o "$APT_TMP"
  gpg --dearmor --yes -o /etc/apt/keyrings/intel-graphics.gpg "$APT_TMP"
fi
printf '%s\n' "deb [arch=amd64 signed-by=/etc/apt/keyrings/intel-graphics.gpg] https://repositories.intel.com/gpu/ubuntu ${CODENAME} client" > /etc/apt/sources.list.d/intel-graphics.list
if [ ! -s /usr/share/keyrings/oneapi-archive-keyring.gpg ]; then
  curl -fsSL https://apt.repos.intel.com/intel-gpg-keys/GPG-PUB-KEY-INTEL-SW-PRODUCTS.PUB -o "$APT_TMP"
  gpg --dearmor --yes -o /usr/share/keyrings/oneapi-archive-keyring.gpg "$APT_TMP"
fi
printf '%s\n' "deb [signed-by=/usr/share/keyrings/oneapi-archive-keyring.gpg] https://apt.repos.intel.com/oneapi all main" > /etc/apt/sources.list.d/oneAPI.list
apt-get update
SHARED_COMMON_PKG="$(apt-cache show intel-oneapi-compiler-dpcpp-cpp-runtime 2>/dev/null | tr ',' '\n' | sed -n 's/.*\(intel-oneapi-compiler-shared-common-[0-9][0-9.]*\).*/\1/p' | head -n 1 || true)"
if [ -z "$SHARED_COMMON_PKG" ]; then
  SHARED_COMMON_PKG="$(apt-cache pkgnames | grep -E '^intel-oneapi-compiler-shared-common-[0-9]' | sort -V | tail -n 1 || true)"
fi
if [ -z "$SHARED_COMMON_PKG" ]; then
  echo "Intel SYCL runtime probe package (intel-oneapi-compiler-shared-common) is unavailable from apt" >&2
  exit 1
fi
apt-get install -y --no-install-recommends ` + pkgs + ` "$SHARED_COMMON_PKG"
if ! command -v sycl-ls >/dev/null 2>&1; then
  if SYCL_LS="$(sycl_ls_path)"; then
    ln -sf "$SYCL_LS" /usr/local/bin/sycl-ls
  fi
fi
if ! verify_runtime; then
  echo "Intel GPU runtime verification failed after package installation" >&2
  exit 1
fi
echo "Intel GPU runtime ready"
echo "` + wslIntelRuntimeOK + `"
`)
	return b.String()
}
