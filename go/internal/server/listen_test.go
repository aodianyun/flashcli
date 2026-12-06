package server

import (
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
)

func TestListenErrorExplainsBusyPort(t *testing.T) {
	err := &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}
	got := listenError("127.0.0.1:8790", err).Error()
	for _, want := range []string{"127.0.0.1:8790", "address already in use", "config.json", "free port"} {
		if !strings.Contains(got, want) {
			t.Fatalf("listenError = %q, missing %q", got, want)
		}
	}
	if !errors.Is(listenError("x", err), syscall.EADDRINUSE) {
		t.Fatal("listenError dropped the error chain")
	}
}

func TestListenErrorWrapsOtherCauses(t *testing.T) {
	got := listenError("0.0.0.0:8790", syscall.EACCES).Error()
	if !strings.Contains(got, "permission denied") || !strings.Contains(got, "permissions") {
		t.Fatalf("listenError = %q", got)
	}
}
