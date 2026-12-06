package setup

import (
	"io"
	"strings"
	"testing"
)

func TestRunRejectsInvalidControlMode(t *testing.T) {
	for _, mode := range []string{"0777", "0640x", "9999"} {
		t.Run(mode, func(t *testing.T) {
			err := Run(t.Context(), Env{OS: "linux", Arch: "amd64"}, Options{
				DryRun:               true,
				AgentControlFileMode: mode,
			}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "control-file-mode") {
				t.Fatalf("Run error = %v, want a control-file-mode error", err)
			}
		})
	}
}

func TestRunAcceptsDocumentedControlModes(t *testing.T) {
	for _, mode := range []string{"", "0600", "0640", "0644"} {
		if err := Run(t.Context(), Env{OS: "linux", Arch: "amd64"}, Options{
			DryRun:               true,
			AgentControlFileMode: mode,
		}, io.Discard); err != nil {
			t.Fatalf("Run(%q) = %v", mode, err)
		}
	}
}
