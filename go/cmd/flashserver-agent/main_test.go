package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseControlMode(t *testing.T) {
	cases := []struct {
		raw     string
		want    uint32
		wantErr bool
	}{
		{"", 0o640, false},
		{"0600", 0o600, false},
		{"640", 0o640, false},
		{"0644", 0o644, false},
		{"0666", 0, true},
		{"0640x", 0, true},
	}
	for _, tc := range cases {
		got, err := parseControlMode(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%q: err = %v", tc.raw, err)
		}
		if err == nil && uint32(got) != tc.want {
			t.Fatalf("%q: mode = %o, want %o", tc.raw, got, tc.want)
		}
	}
}

func TestValidateLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "127.0.0.1:9999", "[::1]:0", "localhost:0"} {
		if err := validateLoopback(addr); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:0", "[::]:0", "192.168.1.2:0", "example.com:0", "bad"} {
		if err := validateLoopback(addr); err == nil {
			t.Fatalf("%s: expected an error", addr)
		}
	}
}

func TestWriteControlFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "control.json")
	want := controlFile{
		Schema:    1,
		URL:       "http://127.0.0.1:9999",
		Token:     "secret",
		PID:       os.Getpid(),
		Version:   "test",
		StartedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := writeControlFile(path, want, 0o600, ""); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got controlFile
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatal(err)
	}
	if got.Token != "secret" || got.URL != want.URL || got.PID != want.PID {
		t.Fatalf("control file = %+v", got)
	}
}

func TestRemoveOwnControlFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "control.json")
	if err := writeControlFile(path, controlFile{PID: os.Getpid() + 1}, 0o644, ""); err != nil {
		t.Fatal(err)
	}
	removeOwnControlFile(path)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign endpoint was removed: %v", err)
	}
	if err := writeControlFile(path, controlFile{PID: os.Getpid()}, 0o644, ""); err != nil {
		t.Fatal(err)
	}
	removeOwnControlFile(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("own endpoint was not removed: %v", err)
	}
}

func TestSetupBaseArgs(t *testing.T) {
	args := setupBaseArgs("native", "/assets", "/usr", "/home", "flashserver", "/etc/config.json", "127.0.0.1:8790", true)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--agent-managed",
		"--backend native",
		"--no-lock",
		"--bin-dir /assets",
		"--prefix /usr",
		"--home /home",
		"--user flashserver",
		"--config /etc/config.json",
		"--addr 127.0.0.1:8790",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(strings.Join(setupBaseArgs("native", "", "", "", "", "", "", false), " "), "--no-lock") {
		t.Fatal("--no-lock must only be set when the parent holds the lock")
	}
	// setup must never install/replace the Agent from inside an Agent-driven
	// operation; that would kill the process running the operation.
	for _, arg := range args {
		if arg == "--agent" {
			t.Fatalf("agent setup args must not include --agent: %s", joined)
		}
	}
}

func TestAgentInstanceLockRejectsSecondProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent", "control.json")
	release, err := acquireAgentInstanceLock(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := acquireAgentInstanceLock(path)
	if err == nil {
		second()
		t.Fatal("second Agent lock acquisition unexpectedly succeeded")
	}
	release()
	again, err := acquireAgentInstanceLock(path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}
