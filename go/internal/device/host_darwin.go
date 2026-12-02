//go:build darwin

package device

import (
	"context"
	"os/exec"
	"strings"
)

func resolveHostUUID(ctx context.Context) HostUUID {
	out, err := exec.CommandContext(ctx, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return HostUUID{}
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "IOPlatformUUID") {
			continue
		}
		if _, value, ok := strings.Cut(line, "="); ok {
			if got := cleanHostUUID(value, "io-platform"); got.Value != "" {
				return got
			}
		}
	}
	return HostUUID{}
}
