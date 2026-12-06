package errs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestHintClassifiesCommonCauses(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"disk full", &os.PathError{Op: "write", Path: "/x", Err: syscall.ENOSPC}, "free disk space"},
		{"quota", syscall.EDQUOT, "free disk space"},
		{"permission", &os.PathError{Op: "open", Path: "/x", Err: syscall.EACCES}, "permissions"},
		{"eperm", syscall.EPERM, "permissions"},
		{"read-only", syscall.EROFS, "read-only"},
		{"dns", &net.DNSError{Err: "no such host", Name: "example.invalid"}, "DNS"},
		{"timeout", timeoutErr{}, "network timeout"},
		{"canceled", context.Canceled, "cancelled"},
		{"deadline", context.DeadlineExceeded, "timed out"},
		{"too many files", syscall.EMFILE, "too many open files"},
		{"network unreachable", syscall.ENETUNREACH, "network unreachable"},
		{"eof", io.EOF, "connection interrupted"},
		{"reset", syscall.ECONNRESET, "connection interrupted"},
		{"refused", syscall.ECONNREFUSED, "connection refused"},
		{"wrapped", fmt.Errorf("outer: %w", syscall.ENOSPC), "free disk space"},
	}
	for _, c := range cases {
		if got := Hint(c.err); !strings.Contains(got, c.want) {
			t.Errorf("%s: Hint = %q, want substring %q", c.name, got, c.want)
		}
	}
	if got := Hint(errors.New("some app error")); got != "" {
		t.Errorf("unknown error hint = %q", got)
	}
}

func TestWrapKeepsChainAndAddsHint(t *testing.T) {
	base := &os.PathError{Op: "write", Path: "/cache/x", Err: syscall.ENOSPC}
	err := Wrap("download model.safetensors", base)
	msg := err.Error()
	for _, want := range []string{"download model.safetensors", "no space left on device", "free disk space"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("Wrap = %q, missing %q", msg, want)
		}
	}
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Wrap dropped the error chain: %v", err)
	}
	if got := Wrap("op", nil); got != nil {
		t.Fatalf("Wrap(nil) = %v", got)
	}
	if got := Wrap("op", errors.New("plain")); got.Error() != "op: plain" {
		t.Fatalf("plain wrap = %q", got)
	}
}

func TestHTTPHint(t *testing.T) {
	cases := map[int]string{
		401: "authentication",
		403: "access denied",
		404: "not found",
		408: "timeout",
		416: "resume range",
		429: "rate limited",
		503: "retry later",
		302: "",
	}
	for code, want := range cases {
		if got := HTTPHint(code); !strings.Contains(got, want) {
			t.Errorf("HTTPHint(%d) = %q, want %q", code, got, want)
		}
	}
}
