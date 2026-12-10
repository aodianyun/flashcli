//go:build unix

package main

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// End-to-end check of the daemon's termination contract: a SIGTERM stops it
// gracefully and the process exits *by that signal*, not with a plain 0. This is
// the only way to cover main's wiring (watcher -> graceful stop -> re-raise).
func TestBinaryExitsByTheReceivedSignal(t *testing.T) {
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		goBin = "go"
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "flashserver")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build flashserver: %v\n%s", err, out)
	}

	addr := freeAddr(t)
	cmd := exec.Command(bin, "--addr", addr)
	home := filepath.Join(dir, "home")
	cmd.Env = append(os.Environ(), "FLASHCLI_HOME="+home, "HOME="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := false
	defer func() {
		if !exited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	waitHealthy(t, addr)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	err := cmd.Wait()
	exited = true
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	// A handled signal exits with the 128+N convention rather than dying by the
	// signal (see exit_unix.go); the unit declares those statuses in
	// SuccessExitStatus=.
	if !ok || !ws.Exited() || ws.ExitStatus() != 143 {
		t.Fatalf("exit = %v (wait error %v), want exit status 143 for SIGTERM", cmd.ProcessState, err)
	}

	blob, readErr := os.ReadFile(filepath.Join(home, "logs", "flashserver.log"))
	if readErr != nil {
		t.Fatalf("read log: %v", readErr)
	}
	for _, want := range []string{"termination signal terminated received", "shutdown: complete"} {
		if !strings.Contains(string(blob), want) {
			t.Fatalf("log is missing %q:\n%s", want, blob)
		}
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func waitHealthy(t *testing.T, addr string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(15 * time.Second)
	url := "http://" + addr + "/health"
	var lastErr error
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastErr = err
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon did not become healthy at %s: %v", addr, lastErr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
