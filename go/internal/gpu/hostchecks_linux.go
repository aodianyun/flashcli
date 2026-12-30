//go:build linux

package gpu

import (
	"context"
	"fmt"
	"strings"
)

// IntelHostChecks reports the WSL GPU bridge and runtime health for an Intel
// GPU detected inside Windows+WSL. Native Linux Intel hosts have no WSL bridge
// and emit no WSL-specific checks here.
func IntelHostChecks(ctx context.Context, _ []Device) []HostCheck {
	if _, err := wslStat(wslDXGDevicePath); err != nil {
		return nil
	}
	bridgeOK := true
	bridgeDetail := wslDXGDevicePath + " + " + wslDXCorePath
	if _, err := wslStat(wslDXCorePath); err != nil {
		bridgeOK = false
		bridgeDetail = fmt.Sprintf("%s present but %s is unavailable: %v", wslDXGDevicePath, wslDXCorePath, err)
	}
	checks := []HostCheck{{
		Name:   "wsl-gpu-bridge",
		OK:     bridgeOK,
		Detail: bridgeDetail,
	}}
	if caps, _, err := wslProbeZE(ctx); err == nil && len(caps) > 0 {
		checks = append(checks, HostCheck{Name: "level-zero", OK: true, Detail: "Level Zero initialized"})
	} else {
		detail := "Level Zero runtime unavailable"
		if err != nil {
			detail += ": " + err.Error()
		}
		checks = append(checks, HostCheck{Name: "level-zero", OK: false, Detail: detail})
	}
	if caps, err := wslProbeSYCL(ctx); err == nil && len(caps) > 0 {
		detail := "Level Zero GPU enumerated"
		if v := strings.TrimSpace(caps[0].Version); v != "" {
			detail += " (SYCL " + v + ")"
		}
		checks = append(checks, HostCheck{Name: "sycl", OK: true, Detail: detail})
	} else {
		detail := "SYCL runtime unavailable"
		if err != nil {
			detail += ": " + err.Error()
		}
		checks = append(checks, HostCheck{Name: "sycl", OK: false, Detail: detail})
	}
	return checks
}
