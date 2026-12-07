//go:build windows

package device

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

func hostHardware(ctx context.Context) Hardware {
	const script = `$cs = Get-CimInstance Win32_ComputerSystem -ErrorAction SilentlyContinue; ` +
		`$bios = Get-CimInstance Win32_BIOS -ErrorAction SilentlyContinue; ` +
		`[pscustomobject]@{vendor=$cs.Manufacturer; model=$cs.Model; serial=$bios.SerialNumber} | ConvertTo-Json -Compress`
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return Hardware{}
	}
	var parsed struct {
		Vendor string `json:"vendor"`
		Model  string `json:"model"`
		Serial string `json:"serial"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return Hardware{}
	}
	return Hardware{
		Vendor: strings.TrimSpace(parsed.Vendor),
		Model:  strings.TrimSpace(parsed.Model),
		Serial: strings.TrimSpace(parsed.Serial),
	}
}
