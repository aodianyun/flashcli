//go:build linux

package gpu

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestIntelHostChecks(t *testing.T) {
	oldStat, oldZE, oldSYCL := wslStat, wslProbeZE, wslProbeSYCL
	t.Cleanup(func() { wslStat, wslProbeZE, wslProbeSYCL = oldStat, oldZE, oldSYCL })

	missingDXG := errors.New("dxg missing")
	wslStat = func(path string) (os.FileInfo, error) {
		if path == wslDXGDevicePath {
			return nil, missingDXG
		}
		return nil, nil
	}
	if checks := IntelHostChecks(context.Background(), nil); checks != nil {
		t.Fatalf("checks without /dev/dxg = %+v", checks)
	}

	missingBridge := errors.New("bridge missing")
	wslStat = func(path string) (os.FileInfo, error) {
		if path == wslDXCorePath {
			return nil, missingBridge
		}
		return nil, nil
	}
	wslProbeZE = func(context.Context) ([]RuntimeCapability, []zeDeviceIdentity, error) {
		return nil, nil, errors.New("ze unavailable")
	}
	wslProbeSYCL = func(context.Context) ([]RuntimeCapability, error) {
		return nil, errors.New("sycl unavailable")
	}
	checks := IntelHostChecks(context.Background(), nil)
	if len(checks) != 3 {
		t.Fatalf("checks = %+v", checks)
	}
	if checks[0].Name != "wsl-gpu-bridge" || checks[0].OK || !strings.Contains(checks[0].Detail, "bridge missing") {
		t.Fatalf("bridge check = %+v", checks[0])
	}
	if checks[1].Name != "level-zero" || checks[1].OK || !strings.Contains(checks[1].Detail, "ze unavailable") {
		t.Fatalf("level-zero check = %+v", checks[1])
	}
	if checks[2].Name != "sycl" || checks[2].OK || !strings.Contains(checks[2].Detail, "sycl unavailable") {
		t.Fatalf("sycl check = %+v", checks[2])
	}

	wslStat = func(string) (os.FileInfo, error) { return nil, nil }
	wslProbeZE = func(context.Context) ([]RuntimeCapability, []zeDeviceIdentity, error) {
		return []RuntimeCapability{{Name: "ze"}}, []zeDeviceIdentity{{Type: 1, DeviceID: 0x4682}}, nil
	}
	wslProbeSYCL = func(context.Context) ([]RuntimeCapability, error) {
		return []RuntimeCapability{{Name: "sycl", Version: "2026.3.1"}}, nil
	}
	checks = IntelHostChecks(context.Background(), nil)
	if len(checks) != 3 {
		t.Fatalf("healthy checks = %+v", checks)
	}
	if !checks[0].OK || checks[0].Detail != wslDXGDevicePath+" + "+wslDXCorePath {
		t.Fatalf("healthy bridge = %+v", checks[0])
	}
	if !checks[1].OK || checks[1].Detail != "Level Zero initialized" {
		t.Fatalf("healthy level-zero = %+v", checks[1])
	}
	if !checks[2].OK || !strings.Contains(checks[2].Detail, "SYCL 2026.3.1") {
		t.Fatalf("healthy sycl = %+v", checks[2])
	}
}
