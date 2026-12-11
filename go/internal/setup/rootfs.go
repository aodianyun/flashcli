package setup

import "strings"

// ubuntuRootfsName is the official Ubuntu cloud rootfs for the host
// architecture. The WSL2 distro must match the Windows host, so an arm64
// Windows machine imports the arm64 rootfs.
func ubuntuRootfsName(arch string) string {
	if strings.EqualFold(strings.TrimSpace(arch), "arm64") {
		return "noble-server-cloudimg-arm64-root.tar.xz"
	}
	return "noble-server-cloudimg-amd64-root.tar.xz"
}
