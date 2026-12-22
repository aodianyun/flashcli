package nativeexec

import (
	"errors"
	"testing"
)

func TestPlatformSupportedContract(t *testing.T) {
	for _, tc := range []struct {
		goos            string
		wantUnsupported bool
	}{
		{"linux", false},
		{"darwin", false},
		{"windows", true},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			err := platformSupportedFor(tc.goos)
			if tc.wantUnsupported {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("platformSupportedFor(%q) = %v, want errors.Is ErrUnsupported", tc.goos, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("platformSupportedFor(%q) = %v, want nil", tc.goos, err)
			}
		})
	}
}
