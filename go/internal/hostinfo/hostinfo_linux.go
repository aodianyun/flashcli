//go:build linux

package hostinfo

import (
	"os"
	"strings"
)

func kernelRelease() string {
	blob, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(blob))
}

func isWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	blob, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(blob)), "microsoft")
}
