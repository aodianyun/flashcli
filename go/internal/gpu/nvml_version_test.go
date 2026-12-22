package gpu

import "testing"

func TestNVMLCUDAVersionFields(t *testing.T) {
	for _, tc := range []struct {
		version int32
		wantTag string
		wantRaw string
	}{
		{13010, "130", "13.1"},
		{12080, "128", "12.8"},
		{12040, "124", "12.4"},
		{12000, "120", "12.0"},
		{11080, "", "11.8"},
		{0, "", ""},
		{-1, "", ""},
	} {
		if got := cudaTagFromNVMLVersion(tc.version); got != tc.wantTag {
			t.Fatalf("cudaTagFromNVMLVersion(%d) = %q, want %q", tc.version, got, tc.wantTag)
		}
		if got := cudaRawFromNVMLVersion(tc.version); got != tc.wantRaw {
			t.Fatalf("cudaRawFromNVMLVersion(%d) = %q, want %q", tc.version, got, tc.wantRaw)
		}
	}
}
