package device

import (
	"strings"
	"testing"
)

func TestNormalizeGPUModel(t *testing.T) {
	cases := map[string]string{
		"sm89-cu130-linux-x86_64-py312":      "sm89-cu130-linux-x86_64",
		" SM89-CU130-LINUX-X86_64-PY311 ":    "sm89-cu130-linux-x86_64",
		"gfx1151-rocm102-linux-x86_64-py312": "gfx1151-rocm102-linux-x86_64",
		"xelp-ze-windows-x86_64-py312":       "xelp-ze-windows-x86_64",
		"cpu-linux-x86_64":                   "cpu-linux-x86_64",
	}
	for raw, want := range cases {
		if got := NormalizeGPUModel(raw); got != want {
			t.Errorf("NormalizeGPUModel(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDeriveGPUIsDeterministicAndOrderInsensitive(t *testing.T) {
	facts := Facts{
		Host:     HostUUID{Value: "{AABBCCDD-1111-2222-3333-444455556666}", Source: "SMBIOS"},
		GPUModel: "sm89-cu130-linux-x86_64-py312",
		GPUUUIDs: []string{"GPU-B", "GPU-A"},
	}
	first, err := Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Derive(Facts{
		Host:     HostUUID{Value: "aabbccdd-1111-2222-3333-444455556666", Source: "smbios"},
		GPUModel: "sm89-cu130-linux-x86_64-py311",
		GPUUUIDs: []string{"gpu-a", "gpu-b", "GPU-A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != second.DeviceID {
		t.Fatalf("order/py/case changed id: %s != %s", first.DeviceID, second.DeviceID)
	}
	if !strings.HasPrefix(first.DeviceID, IDPrefix) || len(first.DeviceID) != 36 {
		t.Fatalf("id = %q", first.DeviceID)
	}
	if first.GPUModel != "sm89-cu130-linux-x86_64" {
		t.Fatalf("gpu model = %q", first.GPUModel)
	}
}

func TestDeriveChangesWithFacts(t *testing.T) {
	base := Facts{
		Host:     HostUUID{Value: "host-a", Source: "smbios"},
		GPUModel: "sm89-cu130-linux-x86_64",
		GPUUUIDs: []string{"gpu-a"},
	}
	a, err := Derive(base)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Facts){
		"device_uuid": func(f *Facts) { f.Host.Value = "host-b" },
		"gpu_model":   func(f *Facts) { f.GPUModel = "sm120-cu130-linux-x86_64" },
		"gpu_uuid":    func(f *Facts) { f.GPUUUIDs = []string{"gpu-b"} },
		"add_gpu":     func(f *Facts) { f.GPUUUIDs = []string{"gpu-a", "gpu-b"} },
	} {
		next := base
		mutate(&next)
		b, err := Derive(next)
		if err != nil {
			t.Fatal(err)
		}
		if a.DeviceID == b.DeviceID {
			t.Errorf("%s did not change device id", name)
		}
	}
}

func TestDeriveIntegratedGPUWithoutUUID(t *testing.T) {
	facts := Facts{
		Host:       HostUUID{Value: "host-a", Source: "smbios"},
		GPUModel:   "gfx1151-rocm102-linux-x86_64",
		CPUModel:   "AMD RYZEN AI MAX+ 395 w/ Radeon 8060S",
		Integrated: true,
	}
	intelFacts := Facts{
		Host:       HostUUID{Value: "host-a", Source: "smbios"},
		GPUModel:   "xelp-ze-windows-x86_64",
		CPUModel:   "Intel(R) Core(TM) i5-14400",
		Integrated: true,
	}
	if intelResult, err := Derive(intelFacts); err != nil || intelResult.Kind != "gpu-integrated" || intelResult.GPUModel != "xelp-ze-windows-x86_64" {
		t.Fatalf("intel integrated identity = %+v, err=%v", intelResult, err)
	}
	first, err := Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	if first.Kind != "gpu-integrated" || first.DeviceID == "" {
		t.Fatalf("integrated result = %+v", first)
	}
	second, err := Derive(facts)
	if err != nil || second.DeviceID != first.DeviceID {
		t.Fatalf("integrated id must be deterministic: %v", err)
	}
	// Without the integrated flag the historical strictness still applies.
	facts.Integrated = false
	if _, err := Derive(facts); err == nil {
		t.Fatal("GPU without UUID must fail unless integrated")
	}
}

func TestDeriveCPUOnly(t *testing.T) {
	result, err := Derive(Facts{
		Host:     HostUUID{Value: "host-a", Source: "machine-id"},
		CPUModel: "AMD Ryzen 9 7950X 16-Core Processor",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != "cpu" || result.DeviceID == "" {
		t.Fatalf("result = %+v", result)
	}
	if _, err := Derive(Facts{Host: HostUUID{Value: "host-a", Source: "machine-id"}}); err == nil {
		t.Fatal("CPU-only without cpu_model must fail")
	}
	if _, err := Derive(Facts{}); err == nil {
		t.Fatal("empty facts must fail")
	}
}

func TestResolveEnvOverride(t *testing.T) {
	result, err := Resolve("flc_custom_123", Facts{})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID != "flc_custom_123" || result.Source != "env" {
		t.Fatalf("result = %+v", result)
	}
	if _, err := Resolve("bad id with spaces", Facts{}); err == nil {
		t.Fatal("invalid env override accepted")
	}
	if !ValidID("flc_0123456789abcdef0123456789abcdef") {
		t.Fatal("derived id shape rejected")
	}
}

func TestPlaceholderUUIDRejected(t *testing.T) {
	for _, value := range []string{
		"00000000-0000-0000-0000-000000000000",
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"03000200-0400-0500-0006-000700080009",
	} {
		if cleanHostUUID(value, "smbios").Value != "" {
			t.Errorf("placeholder %q accepted", value)
		}
	}
}
