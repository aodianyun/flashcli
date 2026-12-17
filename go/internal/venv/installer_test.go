//go:build !windows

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

func TestInstallArgsSelectsBackend(t *testing.T) {
	t.Setenv("FLASHCLI_VENV_BACKEND", "pip")
	r := &captureRunner{}
	if err := InstallArgs(context.Background(), r, "/v/bin/python", []string{"somepkg"}, true); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || !strings.Contains(strings.Join(r.calls[0], " "), "-m pip install") {
		t.Fatalf("pip backend argv: %v", r.calls)
	}

	uvBin := stubUV(t, "0.9.3")
	t.Setenv("FLASHCLI_VENV_BACKEND", "uv")
	t.Setenv("FLASHCLI_UV_BIN", uvBin)
	r2 := &captureRunner{}
	if err := InstallArgs(context.Background(), r2, "/v/bin/python", []string{"somepkg"}, true); err != nil {
		t.Fatal(err)
	}
	if len(r2.calls) != 1 {
		t.Fatalf("uv backend calls: %v", r2.calls)
	}
	got := r2.calls[0]
	if len(got) < 5 || got[0] != uvBin || got[1] != "pip" || got[2] != "install" || got[3] != "--python" || got[4] != "/v/bin/python" {
		t.Fatalf("uv backend argv: %v", got)
	}
}
