package setup

import (
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/version"
)

func TestCheckUpgradeTarget(t *testing.T) {
	old := version.Version
	version.Version = "1.0.13.20261202"
	t.Cleanup(func() { version.Version = old })

	cases := []struct {
		name    string
		opts    Options
		wantErr bool
	}{
		{"install ignores target", Options{Action: "install", ReleaseVersion: "1.0.1"}, false},
		{"upgrade latest", Options{Action: "upgrade"}, false},
		{"upgrade newer", Options{Action: "upgrade", ReleaseVersion: "1.0.14"}, false},
		{"upgrade same", Options{Action: "upgrade", ReleaseVersion: "1.0.13.20261202"}, false},
		{"upgrade older blocked", Options{Action: "upgrade", ReleaseVersion: "1.0.12"}, true},
		{"upgrade older allowed", Options{Action: "upgrade", ReleaseVersion: "1.0.12", AllowDowngrade: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkUpgradeTarget(tc.opts)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "downgrade") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
