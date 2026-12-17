//go:build !windows

package gpu

import "testing"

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
