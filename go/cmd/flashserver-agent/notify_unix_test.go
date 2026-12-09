//go:build unix

package main

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func receiveNotify(t *testing.T, conn *net.UnixConn) string {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return string(buf[:n])
}

func TestNotifySystemd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify.sock")
	addr := &net.UnixAddr{Name: path, Net: "unixgram"}
	conn, err := net.ListenUnixgram("unixgram", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	t.Setenv("NOTIFY_SOCKET", path)
	if err := notifyReady(); err != nil {
		t.Fatal(err)
	}
	if got := receiveNotify(t, conn); !strings.Contains(got, "READY=1") {
		t.Fatalf("ready datagram = %q", got)
	}
	if err := notifySystemd("WATCHDOG=1\n"); err != nil {
		t.Fatal(err)
	}
	if got := receiveNotify(t, conn); got != "WATCHDOG=1\n" {
		t.Fatalf("watchdog datagram = %q", got)
	}
}

func TestNotifySystemdNoSocket(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	if err := notifyReady(); err != nil {
		t.Fatalf("no socket should be a no-op: %v", err)
	}
}

func TestWatchdogInterval(t *testing.T) {
	t.Setenv("WATCHDOG_USEC", "")
	if got := watchdogInterval(); got != 0 {
		t.Fatalf("empty watchdog = %v", got)
	}
	t.Setenv("WATCHDOG_USEC", "9000000")
	if got := watchdogInterval(); got != 3*time.Second {
		t.Fatalf("watchdog interval = %v", got)
	}
	t.Setenv("WATCHDOG_USEC", "300000")
	if got := watchdogInterval(); got != time.Second {
		t.Fatalf("minimum watchdog interval = %v", got)
	}
}

func TestControlModeAcceptsGroupReadable(t *testing.T) {
	if _, err := parseControlMode("0640"); err != nil {
		t.Fatal(err)
	}
}
