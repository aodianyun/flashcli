//go:build linux

package cpustat

import "testing"

func TestParseCPUInfoMultiSocketPhysicalCores(t *testing.T) {
	blob := `processor : 0
model name : Test Multi-Socket CPU
physical id : 0
core id : 0
cpu cores : 2
cpu MHz : 1000.000

processor : 1
model name : Test Multi-Socket CPU
physical id : 0
core id : 0
cpu cores : 2
cpu MHz : 1000.000

processor : 2
model name : Test Multi-Socket CPU
physical id : 0
core id : 1
cpu cores : 2
cpu MHz : 1000.000

processor : 3
model name : Test Multi-Socket CPU
physical id : 0
core id : 1
cpu cores : 2
cpu MHz : 1000.000

processor : 4
model name : Test Multi-Socket CPU
physical id : 1
core id : 0
cpu cores : 2
cpu MHz : 1000.000

processor : 5
model name : Test Multi-Socket CPU
physical id : 1
core id : 0
cpu cores : 2
cpu MHz : 1000.000

processor : 6
model name : Test Multi-Socket CPU
physical id : 1
core id : 1
cpu cores : 2
cpu MHz : 1000.000

processor : 7
model name : Test Multi-Socket CPU
physical id : 1
core id : 1
cpu cores : 2
cpu MHz : 1000.000
`
	got := parseCPUInfo(blob)
	if got.Model != "Test Multi-Socket CPU" {
		t.Fatalf("model = %q", got.Model)
	}
	if got.Threads != 8 {
		t.Fatalf("threads = %d, want 8", got.Threads)
	}
	if got.PhysicalCores != 4 {
		t.Fatalf("physical cores = %d, want 4 across two sockets", got.PhysicalCores)
	}
	if got.MHz != 1000 {
		t.Fatalf("mhz = %v, want 1000", got.MHz)
	}
}
