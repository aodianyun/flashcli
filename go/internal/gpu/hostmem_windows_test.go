//go:build windows

package gpu

import "testing"

// Real Windows adapter acceptance for the syscall-backed host memory snapshot.
func TestWindowsHostMemoryAdapter(t *testing.T) {
	got := HostMemory()
	if got.Total <= 0 {
		t.Fatalf("Windows host memory total = %d", got.Total)
	}
	if got.Available < 0 || got.Available > got.Total {
		t.Fatalf("Windows host memory available = %d, total = %d", got.Available, got.Total)
	}
	if got.Used != got.Total-got.Available {
		t.Fatalf("Windows host memory inconsistent: %+v", got)
	}
}
