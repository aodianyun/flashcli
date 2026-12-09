package server

import "testing"

func TestReportModelUsesCpuRuntimeKey(t *testing.T) {
	wantCPU := "cpu-linux-" + hostArchToken()
	got := reportModel(deviceIdentity{CPUModel: "AMD Ryzen 7 5700X 8-Core Processor"})
	if got != wantCPU {
		t.Fatalf("cpu report model = %q, want %q", got, wantCPU)
	}
	if got := reportModel(deviceIdentity{GPUModel: "sm89-cu130-linux-x86_64"}); got != "sm89-cu130-linux-x86_64" {
		t.Fatalf("gpu report model = %q", got)
	}
	if got := reportModel(deviceIdentity{GPUModel: "gfx1151-rocm102-linux-x86_64"}); got != "gfx1151-rocm102-linux-x86_64" {
		t.Fatalf("amd report model = %q", got)
	}
}
