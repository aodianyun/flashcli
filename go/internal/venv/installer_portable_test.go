package venv

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type wheelFailRunner struct {
	calls    [][]string
	failures int
	message  string
}

func (r *wheelFailRunner) Run(_ context.Context, argv []string, _ []string) error {
	r.calls = append(r.calls, argv)
	if r.failures > 0 {
		r.failures--
		return errors.New(r.message)
	}
	return nil
}

func TestCorruptWheelCacheRetriesWithoutCache(t *testing.T) {
	r := &wheelFailRunner{
		failures: 1,
		message:  "error: Failed to install: x.whl\n  cause: The wheel is invalid: Invalid Wheel-Version in `WHEEL` file: None",
	}
	inst := &Installer{UV: "uv", Runner: r}
	if err := installSpecWithCacheFallback(context.Background(), inst, "/v/bin/python", []string{"flashcli-bundle[infer]"}); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("calls = %v", r.calls)
	}
	if strings.Contains(strings.Join(r.calls[0], " "), "--no-cache") {
		t.Fatalf("first attempt must use the cache: %v", r.calls[0])
	}
	if !strings.Contains(strings.Join(r.calls[1], " "), "--no-cache") {
		t.Fatalf("retry must bypass the cache: %v", r.calls[1])
	}
}

func TestNonWheelFailureDoesNotRetry(t *testing.T) {
	r := &wheelFailRunner{failures: 1, message: "network is unreachable"}
	inst := &Installer{UV: "uv", Runner: r}
	if err := installSpecWithCacheFallback(context.Background(), inst, "/v/bin/python", []string{"pkg"}); err == nil {
		t.Fatal("expected failure")
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %v", r.calls)
	}
}
