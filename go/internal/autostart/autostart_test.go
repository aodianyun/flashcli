package autostart

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeMarkerPaths(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	state := filepath.Join(t.TempDir(), "state")
	if got, want := NativeMarkerPath(home, state), filepath.Join(home, "flashserver", "autostart"); got != want {
		t.Fatalf("autostart path with home = %q, want %q", got, want)
	}
	if got, want := NativeMarkerPath("", state), filepath.Join(state, "autostart"); got != want {
		t.Fatalf("autostart path with state = %q, want %q", got, want)
	}
	if got, want := NativeStartOncePath(home, state), filepath.Join(home, "flashserver", "start-once"); got != want {
		t.Fatalf("start-once path with home = %q, want %q", got, want)
	}
	if got, want := NativeStartOncePath("", state), filepath.Join(state, "start-once"); got != want {
		t.Fatalf("start-once path with state = %q, want %q", got, want)
	}
}

func TestMarkerReadWriteContract(t *testing.T) {
	if EnabledMarker(true) != "enabled\n" || EnabledMarker(false) != "disabled\n" {
		t.Fatalf("marker content contract changed")
	}
	path := filepath.Join(t.TempDir(), "nested", "autostart")
	if enabled, err := ReadEnabled(path); err != nil || enabled {
		t.Fatalf("missing marker = %v, %v; want false, nil", enabled, err)
	}
	if err := WriteEnabled(path, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "enabled\n" {
		t.Fatalf("enabled marker = %q, %v", data, err)
	}
	if enabled, err := ReadEnabled(path); err != nil || !enabled {
		t.Fatalf("enabled marker read = %v, %v", enabled, err)
	}
	status, err := ReadStatus(path)
	if err != nil || status != "enabled" {
		t.Fatalf("status = %q, %v", status, err)
	}
	if err := WriteEnabled(path, false); err != nil {
		t.Fatal(err)
	}
	if enabled, err := ReadEnabled(path); err != nil || enabled {
		t.Fatalf("disabled marker read = %v, %v", enabled, err)
	}
	if err := os.WriteFile(path, []byte("  Enabled \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if enabled, err := ReadEnabled(path); err != nil || !enabled {
		t.Fatalf("mixed-case marker read = %v, %v", enabled, err)
	}
}

func TestWriteStartOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "start-once")
	if err := WriteStartOnce(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "1\n" {
		t.Fatalf("start-once = %q, %v", data, err)
	}
}
