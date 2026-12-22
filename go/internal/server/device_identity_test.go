package server

import "testing"

func TestReportModelUsesCpuRuntimeKey(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", "cpu-linux-x86_64"},
		{"windows", "amd64", "cpu-windows-x86_64"},
	} {
		got := reportModelFor(deviceIdentity{CPUModel: "AMD Ryzen 7 5700X 8-Core Processor"}, tc.goos, tc.goarch)
		if got != tc.want {
			t.Fatalf("cpu report model for %s/%s = %q, want %s", tc.goos, tc.goarch, got, tc.want)
		}
	}
	if got := reportModel(deviceIdentity{GPUModel: "sm89-cu130-linux-x86_64"}); got != "sm89-cu130-linux-x86_64" {
		t.Fatalf("gpu report model = %q", got)
	}
	if got := reportModel(deviceIdentity{GPUModel: "gfx1151-rocm102-linux-x86_64"}); got != "gfx1151-rocm102-linux-x86_64" {
		t.Fatalf("amd report model = %q", got)
	}
}
