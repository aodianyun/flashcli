package pythonprovision

import (
	"testing"
)

func TestTripletForPlatforms(t *testing.T) {
	cases := []struct {
		goos, machine, want string
		wantErr             bool
	}{
		{"linux", "amd64", "x86_64-unknown-linux-gnu", false},
		{"linux", "arm64", "aarch64-unknown-linux-gnu", false},
		{"windows", "amd64", "x86_64-pc-windows-msvc", false},
		{"windows", "x86_64", "x86_64-pc-windows-msvc", false},
		{"windows", "arm64", "aarch64-pc-windows-msvc", false},
		{"darwin", "amd64", "", true},
		{"windows", "riscv64", "", true},
	}
	for _, tc := range cases {
		got, err := tripletFor(tc.goos, tc.machine)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("tripletFor(%q,%q) = %q, %v; want %q, err=%v", tc.goos, tc.machine, got, err, tc.want, tc.wantErr)
		}
	}
}
