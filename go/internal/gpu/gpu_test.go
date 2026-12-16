package gpu

import "testing"

func TestParse(t *testing.T) {
	devices, err := Parse("0, NVIDIA GeForce RTX 5060 Ti, 16376, 1000, 15376\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Index != 0 || devices[0].MemoryTotal != 16376*1024*1024 {
		t.Fatalf("devices=%+v", devices)
	}
	if devices[0].UnifiedMemory {
		t.Fatalf("dedicated GPU must not be unified: %+v", devices[0])
	}
}

func TestParseBad(t *testing.T) {
	if _, err := Parse("0,bad"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := Parse("0, GPU, bad, 1, 2\n"); err == nil {
		t.Fatal("expected invalid memory field error")
	}
}

func TestParseUnifiedSoCUnavailableMemory(t *testing.T) {
	line := "0, NVIDIA GB10, [N/A], [N/A], [N/A], 0, N/A, 45, 12.3, [N/A], [N/A], 1200, 950, 580.1, On, Default, 12.1, GPU-b6b941f5-392c-20be-9284-84537c679e25\n"
	devices, err := Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 {
		t.Fatalf("devices = %+v", devices)
	}
	d := devices[0]
	if !d.UnifiedMemory {
		t.Fatalf("device must be marked unified: %+v", d)
	}
	if d.Name != "NVIDIA GB10" || d.ComputeCap != "12.1" || d.Accel != "121" ||
		d.UUID != "GPU-b6b941f5-392c-20be-9284-84537c679e25" || d.DriverVersion != "580.1" {
		t.Fatalf("identity = %+v", d)
	}
	if d.MemoryTotal != 0 || d.MemoryUsed != 0 || d.MemoryFree != 0 {
		t.Fatalf("memory should be filled from shared host pool later: %+v", d)
	}

	// Any generic unified SoC reporting unsupported memory is handled the same.
	devices, err = Parse("0, Generic Unified GPU, N/A, N/A, N/A, N/A, N/A, N/A, N/A, N/A, N/A, N/A, N/A, 1.0, N/A, N/A, 12.1, GPU-x\n")
	if err != nil || len(devices) != 1 || !devices[0].UnifiedMemory {
		t.Fatalf("generic unified parse = %+v, err=%v", devices, err)
	}
}

func TestParseTelemetry(t *testing.T) {
	line := "0, NVIDIA GeForce RTX 4060, 8188, 1000, 7188, 27, 12, 55, 40.5, 115.0, 30, 2100, 7001, 591.86, On, Default\n"
	devices, err := Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 {
		t.Fatalf("devices=%+v", devices)
	}
	d := devices[0]
	if d.UtilizationGPU == nil || *d.UtilizationGPU != 27 {
		t.Fatalf("util = %v", d.UtilizationGPU)
	}
	if d.TemperatureC == nil || *d.TemperatureC != 55 {
		t.Fatalf("temp = %v", d.TemperatureC)
	}
	if d.PowerDrawW == nil || *d.PowerDrawW != 40.5 {
		t.Fatalf("power = %v", d.PowerDrawW)
	}
	if d.DriverVersion != "591.86" || d.PersistenceMode != "On" {
		t.Fatalf("driver/persistence = %q/%q", d.DriverVersion, d.PersistenceMode)
	}
}

func TestParseGPUUUID(t *testing.T) {
	line := "0, RTX 4060, 8188, 1000, 7188, N/A, N/A, N/A, N/A, N/A, N/A, N/A, N/A, 591.86, N/A, N/A, 8.9, GPU-abc\n"
	devices, err := Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].UUID != "GPU-abc" {
		t.Fatalf("uuid = %+v", devices)
	}
	d := devices[0]
	if d.Vendor != "nvidia" || d.Kind != "cuda" || d.ComputeCap != "8.9" || d.Accel != "89" {
		t.Fatalf("identity = %+v", d)
	}
}

func TestNVMLCUDAVersionFields(t *testing.T) {
	if got := cudaTagFromNVMLVersion(13010); got != "130" {
		t.Fatalf("cuda tag = %q", got)
	}
	if got := cudaRawFromNVMLVersion(13010); got != "13.1" {
		t.Fatalf("cuda raw = %q", got)
	}
	if got := cudaRawFromNVMLVersion(12080); got != "12.8" {
		t.Fatalf("cuda raw 12.8 = %q", got)
	}
	if got := cudaRawFromNVMLVersion(0); got != "" {
		t.Fatalf("zero cuda raw = %q", got)
	}
}

func TestParseTelemetryUnavailable(t *testing.T) {
	line := "0, RTX 4060, 8188, 1000, 7188, N/A, N/A, N/A, [N/A], [N/A], [N/A], N/A, N/A, 591.86, N/A, N/A\n"
	devices, err := Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	d := devices[0]
	if d.UtilizationGPU != nil || d.PowerDrawW != nil || d.FanSpeedPct != nil {
		t.Fatalf("expected nil telemetry, got %+v", d)
	}
	if d.DriverVersion != "591.86" {
		t.Fatalf("driver = %q", d.DriverVersion)
	}
}

func TestVisibilityEnv(t *testing.T) {
	amd := VisibilityEnv("amd", []string{"0", "2"})
	if len(amd) != 2 || amd[0] != "HIP_VISIBLE_DEVICES=0,2" || amd[1] != "ROCR_VISIBLE_DEVICES=0,2" {
		t.Fatalf("amd visibility = %v", amd)
	}
	nv := VisibilityEnv("nvidia", []string{"1"})
	if len(nv) != 1 || nv[0] != "CUDA_VISIBLE_DEVICES=1" {
		t.Fatalf("nvidia visibility = %v", nv)
	}
}

func TestParseCUDAVersion(t *testing.T) {
	classic := "| NVIDIA-SMI 535.104.05   Driver Version: 535.104.05   CUDA Version: 12.2 |\n"
	if got := ParseCUDAVersion(classic); got != "12.2" {
		t.Fatalf("classic cuda = %q", got)
	}
	umd := "| NVIDIA-SMI 610.57.01   KMD Version: 610.88   CUDA UMD Version: 13.3 |\n"
	if got := ParseCUDAVersion(umd); got != "13.3" {
		t.Fatalf("umd cuda = %q", got)
	}
	if got := ParseCUDAVersion("no header"); got != "" {
		t.Fatalf("missing cuda = %q", got)
	}
}

func TestParseProcesses(t *testing.T) {
	procs := ParseProcesses("1234, python, 3072\nbad-line\n5678, /usr/bin/python3, N/A\n")
	if len(procs) != 1 {
		t.Fatalf("procs = %+v", procs)
	}
	if procs[0].PID != 1234 || procs[0].Name != "python" || procs[0].MemoryBytes != 3072*1024*1024 {
		t.Fatalf("proc = %+v", procs[0])
	}
}
