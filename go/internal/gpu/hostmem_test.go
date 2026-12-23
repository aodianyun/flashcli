package gpu

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseProcMemInfo(t *testing.T) {
	blob := `MemTotal:       131072000 kB
MemFree:         1000000 kB
MemAvailable:    65536000 kB
SwapTotal:        1048576 kB
SwapFree:          524288 kB
`
	got := parseProcMemInfo(blob)
	if got.Total != 131072000*1024 || got.Available != 65536000*1024 ||
		got.SwapTotal != 1048576*1024 || got.SwapFree != 524288*1024 {
		t.Fatalf("parsed = %+v", got)
	}
}

func TestCombineHostMemoryCgroupLimit(t *testing.T) {
	raw := procMemInfo{Total: 128 << 30, Available: 100 << 30, SwapTotal: 2 << 30, SwapFree: 1 << 30}
	// No cgroup limit: plain host meminfo.
	got := combineHostMemory(raw, 0, 0)
	if got.Total != 128<<30 || got.Available != 100<<30 || got.Used != 28<<30 {
		t.Fatalf("host memory = %+v", got)
	}
	// A smaller cgroup limit caps both total and available.
	got = combineHostMemory(raw, 32<<30, 8<<30)
	if got.Total != 32<<30 || got.Available != 24<<30 || got.Used != 8<<30 {
		t.Fatalf("cgroup capped = %+v", got)
	}
	// A large limit never raises the host total.
	got = combineHostMemory(raw, 256<<30, 0)
	if got.Total != 128<<30 || got.Available != 100<<30 {
		t.Fatalf("cgroup above host = %+v", got)
	}
	// Missing meminfo (non-Linux): total/available fall back to cgroup data.
	got = combineHostMemory(procMemInfo{}, 16<<30, 4<<30)
	if got.Total != 16<<30 || got.Available != 12<<30 || got.Used != 4<<30 {
		t.Fatalf("cgroup only = %+v", got)
	}
}

func TestCombineWindowsMemory(t *testing.T) {
	got := combineWindowsMemory(32<<30, 20<<30, 40<<30, 26<<30)
	if got.Total != 32<<30 || got.Available != 20<<30 || got.Used != 12<<30 {
		t.Fatalf("physical memory = %+v", got)
	}
	if got.SwapTotal != 8<<30 || got.SwapFree != 6<<30 {
		t.Fatalf("page-file portion = %+v", got)
	}
	// Available physical memory can never exceed the total.
	got = combineWindowsMemory(16<<30, 20<<30, 16<<30, 20<<30)
	if got.Total != 16<<30 || got.Available != 16<<30 || got.Used != 0 {
		t.Fatalf("clamped memory = %+v", got)
	}
	if got.SwapTotal != 0 || got.SwapFree != 0 {
		t.Fatalf("unexpected swap when page file equals physical memory: %+v", got)
	}
}

func TestReadCgroupMemoryV2AndV1(t *testing.T) {
	v2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(v2, "memory.max"), []byte("17179869184\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2, "memory.current"), []byte("1073741824\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	limit, used := readCgroupMemoryAt(v2)
	if limit != 16<<30 || used != 1<<30 {
		t.Fatalf("v2 cgroup = %d/%d", limit, used)
	}

	v1 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(v1, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1, "memory", "memory.limit_in_bytes"), []byte("8589934592\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1, "memory", "memory.usage_in_bytes"), []byte("2147483648\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	limit, used = readCgroupMemoryAt(v1)
	if limit != 8<<30 || used != 2<<30 {
		t.Fatalf("v1 cgroup = %d/%d", limit, used)
	}
}

func TestHostMemoryAtUsesBothSources(t *testing.T) {
	root := t.TempDir()
	meminfo := filepath.Join(root, "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cgroup := filepath.Join(root, "cgroup")
	if err := os.MkdirAll(cgroup, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgroup, "memory.max"), []byte("max\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := hostMemoryAt(meminfo, cgroup)
	if got.Total != 32<<30 || got.Available != 16<<30 || got.Used != 16<<30 {
		t.Fatalf("host memory = %+v", got)
	}
}

func TestFillUnifiedMemoryWith(t *testing.T) {
	mem := MemorySnapshot{Total: 128 << 30, Available: 100 << 30, Used: 28 << 30}
	devices := []Device{
		{Index: 0, Name: "NVIDIA GB10", Vendor: "nvidia", Kind: "cuda", UnifiedMemory: true},
		{Index: 1, Name: "RTX 4090", Vendor: "nvidia", Kind: "cuda", MemoryTotal: 24 << 30, MemoryFree: 20 << 30},
		{Index: 2, Name: "Radeon", Vendor: "amd", Kind: "rocm", UnifiedMemory: true, MemoryTotal: 2 << 30},
	}
	got := fillUnifiedMemoryWith(devices, mem)
	for _, idx := range []int{0, 2} {
		d := got[idx]
		if d.MemoryTotal != mem.Total || d.MemoryFree != mem.Available || d.MemoryUsed != mem.Used {
			t.Fatalf("unified device %d = %+v", idx, d)
		}
	}
	if got[1].MemoryTotal != 24<<30 || got[1].MemoryFree != 20<<30 {
		t.Fatalf("dedicated device changed: %+v", got[1])
	}
	if devices[0].MemoryTotal != 0 {
		t.Fatal("fillUnifiedMemoryWith mutated the input slice")
	}

	// Without a shared snapshot, existing values stay as the fallback.
	fallback := []Device{{Vendor: "amd", UnifiedMemory: true, MemoryTotal: 122 << 30, MemoryFree: 119 << 30}}
	got = fillUnifiedMemoryWith(fallback, MemorySnapshot{})
	if got[0].MemoryTotal != 122<<30 || got[0].MemoryFree != 119<<30 {
		t.Fatalf("fallback memory = %+v", got[0])
	}
}
