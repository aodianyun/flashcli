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
