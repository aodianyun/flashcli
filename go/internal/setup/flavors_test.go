package setup

import (
	"strings"
	"testing"
)

func TestValidateWindowsFlavorChoice(t *testing.T) {
	cases := []struct {
		name       string
		state      windowsFlavorState
		backend    string
		opts       Options
		wantSubstr string
	}{
		{"native fresh", windowsFlavorState{}, "native", Options{Action: "install"}, ""},
		{"native repair", windowsFlavorState{Native: true}, "native", Options{Action: "repair"}, ""},
		{"wsl fresh", windowsFlavorState{}, "wsl", Options{Action: "install"}, ""},
		{"wsl repair", windowsFlavorState{WSL: true}, "wsl", Options{Action: "repair"}, ""},
		{"native with wsl installed", windowsFlavorState{WSL: true}, "native", Options{Action: "install"}, "Windows + WSL"},
		{"wsl with native installed", windowsFlavorState{Native: true}, "wsl", Options{Action: "install"}, "native Windows"},
		{"uninstall may target other flavor", windowsFlavorState{Native: true}, "wsl", Options{Action: "uninstall", Uninstall: true}, ""},
		{"service control is not an install", windowsFlavorState{WSL: true}, "native", Options{Action: "install", StartService: true}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWindowsFlavorChoice(tc.state, tc.backend, tc.opts)
			if tc.wantSubstr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.wantSubstr)
			}
		})
	}
}
