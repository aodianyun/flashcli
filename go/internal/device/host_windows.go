//go:build windows

package device

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func resolveHostUUID(ctx context.Context) HostUUID {
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(c, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"(Get-CimInstance Win32_ComputerSystemProduct).UUID").Output(); err == nil {
		if got := cleanHostUUID(string(out), "smbios"); got.Value != "" {
			return got
		}
	}
	out, err := exec.CommandContext(c, "reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "MachineGuid") {
				fields := strings.Fields(line)
				if len(fields) > 0 {
					if got := cleanHostUUID(fields[len(fields)-1], "machineguid"); got.Value != "" {
						return got
					}
				}
			}
		}
	}
	return HostUUID{}
}
