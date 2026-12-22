package runtimecontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type recordedCommand struct {
	name string
	args []string
}

func (c recordedCommand) String() string {
	if len(c.args) == 0 {
		return c.name
	}
	return c.name + " " + strings.Join(c.args, " ")
}

type scriptedRunner struct {
	calls  []recordedCommand
	handle func(name string, args []string) commandOutcome
}

func (r *scriptedRunner) run(_ context.Context, name string, args ...string) commandOutcome {
	copied := append([]string(nil), args...)
	r.calls = append(r.calls, recordedCommand{name: name, args: copied})
	if r.handle != nil {
		return r.handle(name, args)
	}
	return commandOutcome{}
}

func (r *scriptedRunner) commandStrings() []string {
	out := make([]string, 0, len(r.calls))
	for _, call := range r.calls {
		out = append(out, call.String())
	}
	return out
}

func newLinuxCoreForTest(service string, run *scriptedRunner, markerPath string) *systemdCore {
	core := newSystemdCore(service, serviceFlavorSystemd, run.run)
	core.markerPath = markerPath
	return core
}

func newWSLCoreForTest(service, distro string, guest, host *scriptedRunner, executable string) *systemdCore {
	core := newSystemdCore(service, serviceFlavorWSL, guest.run)
	core.distro = distro
	core.runHost = host.run
	core.hostExec = func() string { return executable }
	return core
}

func TestSystemdCoreLinuxLifecycleCommands(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "etc", "autostart")
	run := &scriptedRunner{handle: func(name string, args []string) commandOutcome {
		switch name {
		case "systemctl":
			if len(args) > 0 && args[0] == "is-enabled" {
				return commandOutcome{Output: []byte("enabled\n")}
			}
			return commandOutcome{}
		case "journalctl":
			return commandOutcome{Output: []byte("line1\nline2\n")}
		default:
			return commandOutcome{}
		}
	}}
	a := newLinuxCoreForTest("flashserver", run, markerPath)
	ctx := context.Background()

	if installed, err := a.Installed(ctx); err != nil || !installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	if active, err := a.Active(ctx); err != nil || !active {
		t.Fatalf("Active = %v, %v", active, err)
	}
	for _, call := range []func(context.Context) error{a.Start, a.Stop, a.Restart} {
		if err := call(ctx); err != nil {
			t.Fatalf("lifecycle: %v", err)
		}
	}
	if enabled, err := a.Autostart(ctx); err != nil || !enabled {
		t.Fatalf("Autostart = %v, %v", enabled, err)
	}
	if err := a.SetAutostart(ctx, false); err != nil {
		t.Fatalf("disable autostart: %v", err)
	}
	if err := a.SetAutostart(ctx, true); err != nil {
		t.Fatalf("enable autostart: %v", err)
	}
	marker, err := os.ReadFile(markerPath)
	if err != nil || strings.TrimSpace(string(marker)) != "enabled" {
		t.Fatalf("marker = %q, %v", marker, err)
	}
	logs, err := a.Logs(ctx, 7)
	if err != nil || !strings.Contains(logs, "line1") {
		t.Fatalf("Logs = %q, %v", logs, err)
	}
	for _, want := range []string{
		"systemctl cat flashserver",
		"systemctl is-active --quiet flashserver",
		"systemctl reset-failed flashserver",
		"systemctl start flashserver",
		"systemctl stop flashserver",
		"systemctl restart flashserver",
		"systemctl is-enabled flashserver",
		"systemctl disable flashserver",
		"systemctl enable flashserver",
		"journalctl -u flashserver -n 7 --no-pager",
	} {
		found := false
		for _, got := range run.commandStrings() {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("calls missing %q:\n%s", want, strings.Join(run.commandStrings(), "\n"))
		}
	}
}

func TestWSLGuestCommandKeepsExecutableName(t *testing.T) {
	got := strings.Join(wslGuestArgs("flashserver_ubuntu", "systemctl", "is-active", "--quiet", "flashserver"), " ")
	want := "-d flashserver_ubuntu -u root -- systemctl is-active --quiet flashserver"
	if got != want {
		t.Fatalf("wsl guest args = %q, want %q", got, want)
	}
}

func TestSystemdCoreAutostartStates(t *testing.T) {
	cases := []struct {
		name        string
		output      string
		err         error
		exited      bool
		code        int
		wantEnabled bool
		wantErr     bool
	}{
		{name: "enabled", output: "enabled\n", wantEnabled: true},
		{name: "enabled-runtime", output: "enabled-runtime\n", wantEnabled: true},
		{name: "disabled", output: "disabled\n", err: errors.New("exit status 1"), exited: true, code: 1},
		{name: "static", output: "static\n", err: errors.New("exit status 1"), exited: true, code: 1},
		{name: "unknown", output: "weird-state\n", wantErr: true},
		{name: "unknown with error", output: "weird-state\n", err: errors.New("exit status 1"), exited: true, code: 1, wantErr: true},
	}
	for _, tc := range cases {
		for _, flavor := range []serviceFlavor{serviceFlavorSystemd, serviceFlavorWSL} {
			t.Run(tc.name+"/"+flavorName(flavor), func(t *testing.T) {
				run := &scriptedRunner{handle: func(string, []string) commandOutcome {
					return commandOutcome{Output: []byte(tc.output), Err: tc.err, Exited: tc.exited, ExitCode: tc.code}
				}}
				a := newSystemdCore("flashserver", flavor, run.run)
				enabled, err := a.Autostart(context.Background())
				if tc.wantErr {
					if err == nil {
						t.Fatal("expected an error for unknown is-enabled output")
					}
					return
				}
				if err != nil || enabled != tc.wantEnabled {
					t.Fatalf("Autostart = %v, %v; want %v", enabled, err, tc.wantEnabled)
				}
			})
		}
	}
}

func flavorName(flavor serviceFlavor) string {
	if flavor == serviceFlavorWSL {
		return "wsl"
	}
	return "systemd"
}

func TestSystemdCoreInactiveAndMissing(t *testing.T) {
	ctx := context.Background()
	run := &scriptedRunner{}
	a := newLinuxCoreForTest("flashserver", run, filepath.Join(t.TempDir(), "autostart"))

	for _, code := range []int{3, 4} {
		run.handle = func(string, []string) commandOutcome {
			return commandOutcome{Err: errors.New("not active"), Exited: true, ExitCode: code}
		}
		if active, err := a.Active(ctx); err != nil || active {
			t.Fatalf("Active exit %d = %v, %v", code, active, err)
		}
	}
	run.handle = func(string, []string) commandOutcome {
		return commandOutcome{Output: []byte("inactive\n"), Err: errors.New("exit status 1"), Exited: true, ExitCode: 1}
	}
	if _, err := a.Active(ctx); err == nil || !strings.Contains(err.Error(), "systemctl is-active") {
		t.Fatalf("expected a wrapped systemctl error for exit 1, got %v", err)
	}
	run.handle = func(string, []string) commandOutcome {
		return commandOutcome{Err: errors.New("cannot execute")}
	}
	if _, err := a.Active(ctx); err == nil || !strings.Contains(err.Error(), "systemctl is-active") {
		t.Fatalf("expected a wrapped systemctl error for a non-exit failure, got %v", err)
	}

	run.handle = func(string, []string) commandOutcome {
		return commandOutcome{Output: []byte("No files found for flashserver.service.\n"), Err: errors.New("exit status 1"), Exited: true, ExitCode: 1}
	}
	if installed, err := a.Installed(ctx); err != nil || installed {
		t.Fatalf("not installed = %v, %v", installed, err)
	}
	run.handle = func(string, []string) commandOutcome {
		return commandOutcome{
			Output:   []byte("System has not been booted with systemd as init system (PID 1). Can't operate."),
			Err:      errors.New("exit status 2"),
			Exited:   true,
			ExitCode: 2,
		}
	}
	if _, err := a.Installed(ctx); err == nil {
		t.Fatal("expected a systemd/bus error instead of 'not installed'")
	}
	run.handle = func(string, []string) commandOutcome {
		return commandOutcome{Output: []byte("cannot execute systemctl"), Err: errors.New("cannot execute")}
	}
	if _, err := a.Installed(ctx); err == nil {
		t.Fatal("expected an error when systemctl cannot be executed")
	}
}

func TestSystemdCoreWSLTreatsExitAsNotInstalled(t *testing.T) {
	ctx := context.Background()
	guest := &scriptedRunner{handle: func(string, []string) commandOutcome {
		return commandOutcome{Output: []byte("service unavailable"), Err: errors.New("exit status 1"), Exited: true, ExitCode: 1}
	}}
	host := &scriptedRunner{}
	a := newWSLCoreForTest("flashserver", "test-distro", guest, host, "wsl-stub")
	if installed, err := a.Installed(ctx); err != nil || installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	guest.handle = func(string, []string) commandOutcome {
		return commandOutcome{Err: errors.New("cannot execute")}
	}
	if _, err := a.Installed(ctx); err == nil || !strings.Contains(err.Error(), "wsl systemctl cat") {
		t.Fatalf("expected a wrapped wsl error, got %v", err)
	}
}

func TestSystemdCoreActionFailures(t *testing.T) {
	ctx := context.Background()
	run := &scriptedRunner{handle: func(string, []string) commandOutcome {
		return commandOutcome{Output: []byte("unit failed"), Err: errors.New("exit status 5"), Exited: true, ExitCode: 5}
	}}
	a := newLinuxCoreForTest("flashserver", run, filepath.Join(t.TempDir(), "autostart"))
	for name, call := range map[string]func(context.Context) error{
		"start": a.Start, "stop": a.Stop, "restart": a.Restart,
	} {
		if err := call(ctx); err == nil || !strings.Contains(err.Error(), "systemctl") {
			t.Fatalf("%s error = %v", name, err)
		}
	}
	logs, err := a.Logs(ctx, 5)
	if err == nil || logs != "unit failed" || !strings.Contains(err.Error(), "journalctl") {
		t.Fatalf("Logs = %q, %v", logs, err)
	}
	run.handle = func(name string, args []string) commandOutcome {
		if name == "systemctl" && len(args) > 0 && args[0] == "is-enabled" {
			return commandOutcome{Output: []byte("unknown\n"), Err: errors.New("exit status 5"), Exited: true, ExitCode: 5}
		}
		return commandOutcome{Err: errors.New("exit status 5"), Exited: true, ExitCode: 5}
	}
	if _, err := a.Autostart(ctx); err == nil || !strings.Contains(err.Error(), "systemctl is-enabled") {
		t.Fatalf("Autostart error = %v", err)
	}
	if err := a.SetAutostart(ctx, true); err == nil || !strings.Contains(err.Error(), "systemctl enable") {
		t.Fatalf("SetAutostart error = %v", err)
	}
	if _, err := os.Stat(a.markerPath); !os.IsNotExist(err) {
		t.Fatalf("marker written after failed systemctl enable: %v", err)
	}
}

func TestSystemdCoreWSLCommands(t *testing.T) {
	ctx := context.Background()
	guest := &scriptedRunner{handle: func(name string, args []string) commandOutcome {
		if name == "systemctl" && len(args) > 0 && args[0] == "is-enabled" {
			return commandOutcome{Output: []byte("enabled\n")}
		}
		return commandOutcome{}
	}}
	host := &scriptedRunner{}
	a := newWSLCoreForTest("flashserver", "test-distro", guest, host, "wsl-stub")

	if err := a.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.SetAutostart(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := a.CloseHost(ctx); err != nil {
		t.Fatal(err)
	}
	// StartIfEnabled is a no-op for service-manager adapters.
	before := len(guest.calls) + len(host.calls)
	if err := a.StartIfEnabled(ctx); err != nil {
		t.Fatalf("StartIfEnabled: %v", err)
	}
	if after := len(guest.calls) + len(host.calls); after != before {
		t.Fatalf("StartIfEnabled invoked commands: before=%d after=%d", before, after)
	}
	for _, want := range []string{
		"systemctl stop flashserver",
		"pkill -f sleep infinity",
		"systemctl enable flashserver",
	} {
		found := false
		for _, got := range guest.commandStrings() {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("guest calls missing %q:\n%s", want, strings.Join(guest.commandStrings(), "\n"))
		}
	}
	for _, want := range []string{
		"schtasks.exe /Change /TN " + wslAutostartTask + " /ENABLE",
		"wsl-stub --terminate test-distro",
	} {
		found := false
		for _, got := range host.commandStrings() {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("host calls missing %q:\n%s", want, strings.Join(host.commandStrings(), "\n"))
		}
	}
}

func TestSystemdCoreStartIfEnabledNoop(t *testing.T) {
	for _, flavor := range []serviceFlavor{serviceFlavorSystemd, serviceFlavorWSL} {
		run := &scriptedRunner{}
		a := newSystemdCore("flashserver", flavor, run.run)
		if err := a.StartIfEnabled(context.Background()); err != nil {
			t.Fatalf("%s StartIfEnabled: %v", flavorName(flavor), err)
		}
		if len(run.calls) != 0 {
			t.Fatalf("%s StartIfEnabled invoked commands: %v", flavorName(flavor), run.commandStrings())
		}
	}
}

func TestUnsupportedAdapterContract(t *testing.T) {
	a := unsupportedAdapter{}
	ctx := context.Background()
	if installed, err := a.Installed(ctx); err != nil || installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	if active, err := a.Active(ctx); err != nil || active {
		t.Fatalf("Active = %v, %v", active, err)
	}
	if err := a.StartIfEnabled(ctx); !errors.Is(err, errUnsupported) {
		t.Fatalf("StartIfEnabled = %v, want errUnsupported", err)
	}
	if enabled, err := a.Autostart(ctx); !errors.Is(err, errAutostartUnsupported) || enabled {
		t.Fatalf("Autostart = %v, %v; want errAutostartUnsupported", enabled, err)
	}
	if err := a.SetAutostart(ctx, true); !errors.Is(err, errAutostartUnsupported) {
		t.Fatalf("SetAutostart = %v, want errAutostartUnsupported", err)
	}
	if err := a.CloseHost(ctx); err != nil {
		t.Fatalf("CloseHost = %v", err)
	}
	if _, err := a.Logs(ctx, 10); !errors.Is(err, errUnsupported) {
		t.Fatalf("Logs = %v, want errUnsupported", err)
	}
}

func TestParseEnabledState(t *testing.T) {
	cases := []struct {
		out     string
		enabled bool
		known   bool
	}{
		{"enabled\n", true, true},
		{" enabled-runtime \n", true, true},
		{"disabled\n", false, true},
		{"masked\n", false, true},
		{"static\n", false, true},
		{"not-found\n", false, true},
		{"weird-state\n", false, false},
		{"", false, false},
	}
	for _, tc := range cases {
		enabled, known := parseEnabledState([]byte(tc.out))
		if enabled != tc.enabled || known != tc.known {
			t.Fatalf("parseEnabledState(%q) = %v, %v; want %v, %v", tc.out, enabled, known, tc.enabled, tc.known)
		}
	}
}

func TestResolveWSLExecutable(t *testing.T) {
	const candidate = `C:\Windows\System32\wsl.exe`
	pathFor := func(root string) string { return root + `\System32\wsl.exe` }

	got := resolveWSLExecutable(`C:\Windows`, pathFor, func(path string) bool {
		return path == candidate
	})
	if got != candidate {
		t.Fatalf("resolved = %q, want %q", got, candidate)
	}

	got = resolveWSLExecutable(`C:\Missing`, pathFor, func(string) bool { return false })
	if got != "wsl.exe" {
		t.Fatalf("missing candidate resolved = %q, want PATH fallback", got)
	}

	calls := 0
	got = resolveWSLExecutable("", pathFor, func(string) bool {
		calls++
		return true
	})
	if got != "wsl.exe" || calls != 0 {
		t.Fatalf("empty SystemRoot resolved = %q (probes=%d), want PATH fallback without probes", got, calls)
	}
}
