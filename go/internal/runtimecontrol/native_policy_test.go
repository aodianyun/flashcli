package runtimecontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeNativeAdapterOptions(t *testing.T) {
	if _, err := normalizeNativeAdapterOptions(NativeAdapterOptions{}); err == nil {
		t.Fatal("normalize without state dir succeeded")
	} else if !strings.Contains(err.Error(), "state directory") {
		t.Fatalf("error = %v, want a state-directory error", err)
	}
	if _, err := normalizeNativeAdapterOptions(NativeAdapterOptions{StateDir: "  "}); err == nil {
		t.Fatal("normalize with blank state dir succeeded")
	}

	stateDir := t.TempDir()
	opts, err := normalizeNativeAdapterOptions(NativeAdapterOptions{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Service != "flashserver" || opts.FlashserverBin != "flashserver.exe" {
		t.Fatalf("defaults = %+v", opts)
	}
	if !filepath.IsAbs(opts.StateDir) {
		t.Fatalf("StateDir = %q, want absolute", opts.StateDir)
	}

	opts, err = normalizeNativeAdapterOptions(NativeAdapterOptions{
		Service:        "custom",
		FlashserverBin: `C:\bin\flashserver-custom.exe`,
		StateDir:       stateDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Service != "custom" || opts.FlashserverBin != `C:\bin\flashserver-custom.exe` {
		t.Fatalf("explicit options changed: %+v", opts)
	}
}

func TestNativePathSelection(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	state := filepath.Join(t.TempDir(), "state")
	if got, want := nativeAutostartFile(home, state), filepath.Join(home, "flashserver", "autostart"); got != want {
		t.Fatalf("autostart with home = %q, want %q", got, want)
	}
	if got, want := nativeAutostartFile("", state), filepath.Join(state, "autostart"); got != want {
		t.Fatalf("autostart with state = %q, want %q", got, want)
	}
	if got, want := nativeStartOnceFile(home, state), filepath.Join(home, "flashserver", "start-once"); got != want {
		t.Fatalf("start-once with home = %q, want %q", got, want)
	}
	if got, want := nativeStartOnceFile("", state), filepath.Join(state, "start-once"); got != want {
		t.Fatalf("start-once with state = %q, want %q", got, want)
	}
	customLog := filepath.Join(t.TempDir(), "custom.log")
	if got := nativeLogFile(customLog, state); got != customLog {
		t.Fatalf("custom log path = %q, want %q", got, customLog)
	}
	if got, want := nativeLogFile("", state), filepath.Join(state, "logs", "flashserver.log"); got != want {
		t.Fatalf("default log path = %q, want %q", got, want)
	}
}

func TestNativeAutostartMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "autostart")
	if enabled, err := readNativeAutostart(path); err != nil || enabled {
		t.Fatalf("missing marker = %v, %v; want false, nil", enabled, err)
	}
	if err := writeNativeAutostart(path, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "enabled\n" {
		t.Fatalf("enabled marker = %q, %v", data, err)
	}
	if enabled, err := readNativeAutostart(path); err != nil || !enabled {
		t.Fatalf("enabled marker read = %v, %v", enabled, err)
	}
	if err := writeNativeAutostart(path, false); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "disabled\n" {
		t.Fatalf("disabled marker = %q, %v", data, err)
	}
	if enabled, err := readNativeAutostart(path); err != nil || enabled {
		t.Fatalf("disabled marker read = %v, %v", enabled, err)
	}
	if err := os.WriteFile(path, []byte("  Enabled \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if enabled, err := readNativeAutostart(path); err != nil || !enabled {
		t.Fatalf("mixed-case marker read = %v, %v", enabled, err)
	}
}

func TestParsePID(t *testing.T) {
	cases := map[string]int{
		"":        0,
		"notpid":  0,
		"0\n":     0,
		"-3\n":    0,
		" 42 \n":  42,
		"14":      14,
		"12\n34":  0,
		"0000001": 1,
	}
	for input, want := range cases {
		if got := parsePID([]byte(input)); got != want {
			t.Fatalf("parsePID(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestReadPIDFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flashserver.pid")
	if got := readPIDFile(path); got != 0 {
		t.Fatalf("missing pid file = %d, want 0", got)
	}
	if err := os.WriteFile(path, []byte(" 77\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readPIDFile(path); got != 77 {
		t.Fatalf("pid file = %d, want 77", got)
	}
}

func TestVerifyRecordedPID(t *testing.T) {
	sentinel := errors.New("query failed")
	cases := []struct {
		name      string
		pid       int
		alive     bool
		owned     bool
		matchErr  error
		wantPID   int
		wantErr   bool
		wantClear int
		wantMatch int
	}{
		{name: "no pid", pid: 0, wantPID: 0},
		{name: "dead pid", pid: 10, alive: false, wantPID: 0, wantClear: 1},
		{name: "reused pid", pid: 11, alive: true, owned: false, wantPID: 0, wantClear: 1, wantMatch: 1},
		{name: "owned pid", pid: 12, alive: true, owned: true, wantPID: 12, wantMatch: 1},
		{name: "match error", pid: 13, alive: true, matchErr: sentinel, wantErr: true, wantMatch: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleared := 0
			matches := 0
			got, err := verifyRecordedPID(tc.pid,
				func(int) bool { return tc.alive },
				func(int) (bool, error) {
					matches++
					return tc.owned, tc.matchErr
				},
				func(int) { cleared++ },
			)
			if tc.wantErr {
				if !errors.Is(err, sentinel) {
					t.Fatalf("err = %v, want wrapped sentinel", err)
				}
				if !strings.Contains(err.Error(), "verify recorded flashserver process 13") {
					t.Fatalf("err = %v, want process context", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got != tc.wantPID {
				t.Fatalf("pid = %d, want %d", got, tc.wantPID)
			}
			if cleared != tc.wantClear {
				t.Fatalf("clear calls = %d, want %d", cleared, tc.wantClear)
			}
			if matches != tc.wantMatch {
				t.Fatalf("match calls = %d, want %d", matches, tc.wantMatch)
			}
		})
	}
}

func TestRunStartIfEnabledPolicy(t *testing.T) {
	startErr := errors.New("start failed")
	cases := []struct {
		name          string
		installed     bool
		installErr    error
		enabled       bool
		enabledErr    error
		startOnce     bool
		startErr      error
		wantStarts    int
		wantConsumes  int
		wantErr       error
		wantAutostart int
	}{
		{name: "not installed", installed: false, wantAutostart: 0},
		{name: "install error", installErr: startErr, wantErr: startErr, wantAutostart: 0},
		{name: "autostart error", installed: true, enabledErr: startErr, wantErr: startErr, wantAutostart: 1},
		{name: "disabled", installed: true, enabled: false, wantAutostart: 1},
		{name: "start-once while disabled", installed: true, startOnce: true, wantStarts: 1, wantConsumes: 1, wantAutostart: 1},
		{name: "enabled", installed: true, enabled: true, wantStarts: 1, wantAutostart: 1},
		{name: "enabled and start-once", installed: true, enabled: true, startOnce: true, wantStarts: 1, wantConsumes: 1, wantAutostart: 1},
		{name: "start failure leaves start-once", installed: true, startOnce: true, startErr: startErr, wantStarts: 1, wantErr: startErr, wantAutostart: 1},
		{name: "start failure with enabled", installed: true, enabled: true, startErr: startErr, wantStarts: 1, wantErr: startErr, wantAutostart: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			starts, consumes, autostartCalls := 0, 0, 0
			err := runStartIfEnabled(ctx,
				func(context.Context) (bool, error) { return tc.installed, tc.installErr },
				func(context.Context) (bool, error) {
					autostartCalls++
					return tc.enabled, tc.enabledErr
				},
				func() bool { return tc.startOnce },
				func(context.Context) error {
					starts++
					return tc.startErr
				},
				func() { consumes++ },
			)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("err = %v", err)
			}
			if starts != tc.wantStarts {
				t.Fatalf("starts = %d, want %d", starts, tc.wantStarts)
			}
			if consumes != tc.wantConsumes {
				t.Fatalf("consume calls = %d, want %d", consumes, tc.wantConsumes)
			}
			if autostartCalls != tc.wantAutostart {
				t.Fatalf("autostart calls = %d, want %d", autostartCalls, tc.wantAutostart)
			}
		})
	}
}

func TestFormatLogTail(t *testing.T) {
	cases := []struct {
		name      string
		data      string
		truncated bool
		tail      int
		want      string
	}{
		{name: "last lines", data: "a\nb\nc\n", tail: 2, want: "b\nc"},
		{name: "all lines", data: "a\nb\nc\n", tail: 10, want: "a\nb\nc"},
		{name: "trailing CRLF", data: "a\r\nb\r\n", tail: 10, want: "a\r\nb"},
		{name: "drop partial first line", data: "partial\none\ntwo\n", truncated: true, tail: 10, want: "one\ntwo"},
		{name: "truncated and tailed", data: "partial\none\ntwo\n", truncated: true, tail: 1, want: "two"},
		{name: "empty", data: "", tail: 5, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatLogTail([]byte(tc.data), tc.truncated, tc.tail); got != tc.want {
				t.Fatalf("formatLogTail = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadNativeLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "flashserver.log")
	if logs, err := readNativeLog(path, 5); err != nil || logs != "" {
		t.Fatalf("missing log = %q, %v; want empty, nil", logs, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if logs, err := readNativeLog(path, 2); err != nil || logs != "two\nthree" {
		t.Fatalf("tail 2 = %q, %v", logs, err)
	}
	if logs, err := readNativeLog(path, 0); err != nil || logs != "one\ntwo\nthree" {
		t.Fatalf("default tail = %q, %v", logs, err)
	}
}
