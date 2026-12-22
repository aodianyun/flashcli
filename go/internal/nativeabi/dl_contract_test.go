package nativeabi

import (
	"errors"
	"testing"
)

func TestLibraryLoadSupportContract(t *testing.T) {
	for _, tc := range []struct {
		goos            string
		wantUnsupported bool
	}{
		{"linux", false},
		{"darwin", false},
		{"windows", true},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			err := libraryLoadSupportFor(tc.goos)
			if tc.wantUnsupported {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("libraryLoadSupportFor(%q) = %v, want errors.Is ErrUnsupported", tc.goos, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("libraryLoadSupportFor(%q) = %v, want nil", tc.goos, err)
			}
		})
	}
}
