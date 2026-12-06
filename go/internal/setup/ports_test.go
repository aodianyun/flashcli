package setup

import (
	"net"
	"strconv"
	"testing"
)

func freeLoopbackPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestSelectLoopbackAddrKeepsFreePort(t *testing.T) {
	port := freeLoopbackPort(t)
	got, err := selectLoopbackAddr("127.0.0.1:"+port, loopbackFallbackPorts)
	if err != nil {
		t.Fatal(err)
	}
	if got != "127.0.0.1:"+port {
		t.Fatalf("selected %q, want the requested free port", got)
	}
}

func TestSelectLoopbackAddrSkipsBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, busyPort, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fallback := freeLoopbackPort(t)

	got, err := selectLoopbackAddr("127.0.0.1:"+busyPort, []string{fallback})
	if err != nil {
		t.Fatalf("selectLoopbackAddr: %v", err)
	}
	if got != "127.0.0.1:"+fallback {
		t.Fatalf("selected %q, want fallback %q", got, fallback)
	}
}

func TestSelectLoopbackAddrLeavesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8790", "192.168.1.5:8790", "[::]:8790"} {
		got, err := selectLoopbackAddr(addr, loopbackFallbackPorts)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		if got != addr {
			t.Fatalf("%s: selected %q, want unchanged", addr, got)
		}
	}
}

func TestSelectLoopbackAddrFailsWhenAllBusy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, busyPort := mustSplit(t, ln.Addr().String())
	if _, err := selectLoopbackAddr("127.0.0.1:"+busyPort, []string{busyPort}); err == nil {
		t.Fatal("expected an error when every candidate is busy")
	}
}

func mustSplit(t *testing.T, addr string) (string, string) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := strconv.Atoi(port); err != nil || n <= 0 {
		t.Fatalf("bad port in %q", addr)
	}
	return host, port
}
