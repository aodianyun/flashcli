//go:build darwin

package device

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

func hostHardware(ctx context.Context) Hardware {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "system_profiler", "SPHardwareDataType", "-json").Output()
	if err != nil {
		return Hardware{}
	}
	var parsed struct {
		Hardware []struct {
			MachineModel string `json:"machine_model"`
			SerialNumber string `json:"serial_number"`
		} `json:"SPHardwareDataType"`
	}
	if json.Unmarshal(out, &parsed) != nil || len(parsed.Hardware) == 0 {
		return Hardware{}
	}
	return Hardware{
		Vendor: "Apple",
		Model:  strings.TrimSpace(parsed.Hardware[0].MachineModel),
		Serial: strings.TrimSpace(parsed.Hardware[0].SerialNumber),
	}
}
