//go:build !windows

package gpu

import "testing"

func TestNVMLMemoryUnavailable(t *testing.T) {
	if !nvmlMemoryUnavailable(3) || !nvmlMemoryUnavailable(13) {
		t.Fatal("NOT_SUPPORTED/FUNCTION_NOT_FOUND must mean unified memory")
	}
	for _, ret := range []int32{0, 1, 2, 4, 12, 999} {
		if nvmlMemoryUnavailable(ret) {
			t.Fatalf("error %d must not be treated as unified memory", ret)
		}
	}
}
