package setup

import (
	"strings"
	"testing"
)

// A termination signal is a clean exit for systemd, so on-failure would never
// recover an unrequested stop; the unit restarts on any exit instead, with a
// start limit so a crash loop does not restart forever.
func TestSystemdUnitRestartsOnAnyExit(t *testing.T) {
	opts := Options{
		ConfigPath:  "/etc/flashserver/config.json",
		Home:        "/var/lib/flashserver/.flashcli",
		ServiceName: "flashserver",
	}
	unit := systemdUnit(opts, "/usr/local/bin")
	for _, want := range []string{
		"Restart=always",
		"RestartSec=3",
		"SuccessExitStatus=130 143",
		"StartLimitIntervalSec=300",
		"StartLimitBurst=10",
		"ExecStart=/usr/local/bin/flashserver --config /etc/flashserver/config.json",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("flashserver unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "Restart=on-failure") {
		t.Fatalf("flashserver unit must not use on-failure:\n%s", unit)
	}
}

func TestAgentSystemdUnit(t *testing.T) {
	opts := Options{
		AgentListen:      "127.0.0.1:0",
		AgentControlFile: "/run/flashcli/control.json",
		ServiceName:      "flashserver",
		AgentAPIURL:      "http://127.0.0.1:8790",
		Home:             "/var/lib/flashserver/.flashcli",
		Token:            "unit-token",
	}
	unit := agentSystemdUnit(opts, "/usr/local/bin")
	for _, want := range []string{
		"ExecStart=/usr/local/bin/flashserver-agent",
		"--listen 127.0.0.1:0",
		"--control-file /run/flashcli/control.json",
		"--service flashserver",
		"--api-url http://127.0.0.1:8790",
		"Environment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli",
		"Environment=HOME=/var/lib/flashserver",
		"Type=notify",
		"NotifyAccess=main",
		"WatchdogSec=30",
		"Restart=always",
		"StartLimitIntervalSec=0",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("agent unit missing %q:\n%s", want, unit)
		}
	}
	// The unit is world-readable; a token here would hand the full management
	// API to any local user. /health is auth-exempt, so the Agent does not need it.
	for _, forbidden := range []string{"--api-token", "unit-token"} {
		if strings.Contains(unit, forbidden) {
			t.Fatalf("agent unit exposes %q:\n%s", forbidden, unit)
		}
	}
}
