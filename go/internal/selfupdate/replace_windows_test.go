//go:build windows

package selfupdate

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestReplaceRunningExecutable(t *testing.T) {
	if os.Getenv("FLASHCLI_REPLACE_HELPER") == "1" {
		ready := os.Getenv("FLASHCLI_REPLACE_READY")
		_ = os.WriteFile(ready, []byte("ready"), 0o644)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "flashcli.exe")
	blob, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, blob, 0o755); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "ready.txt")
	cmd := exec.Command(target, "-test.run=TestReplaceRunningExecutable")
	cmd.Env = append(os.Environ(), "FLASHCLI_REPLACE_HELPER=1", "FLASHCLI_REPLACE_READY="+ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper process did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := Replace(target, []byte("new-binary")); err != nil {
		t.Fatalf("Replace running exe: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new-binary" {
		t.Fatalf("target after replace = %q, %v", got, err)
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	CleanupOld(target)
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("old backup still exists: %v", err)
	}
}
