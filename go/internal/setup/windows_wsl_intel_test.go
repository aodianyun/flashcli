package setup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestWSLIntelProvisionScript(t *testing.T) {
	script := wslIntelProvisionScript()
	for _, want := range []string{
		"/dev/dxg",
		"/usr/lib/wsl/lib/libdxcore.so",
		"repositories.intel.com/gpu/ubuntu",
		"apt.repos.intel.com/oneapi",
		"intel-gpu-compute",
		"intel-oneapi-compiler-dpcpp-cpp-runtime",
		"intel-oneapi-compiler-shared-common",
		"ONEAPI_DEVICE_SELECTOR=level_zero:*",
		"libze_loader\\.so\\.1",
		"FLASHCLI_INTEL_RUNTIME_OK",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("provision script missing %q:\n%s", want, script)
		}
	}
	oneAPISource := strings.Index(script, "oneAPI.list")
	sharedCommon := strings.Index(script, "SHARED_COMMON_PKG=")
	if oneAPISource < 0 || sharedCommon < oneAPISource || !strings.Contains(script[oneAPISource:sharedCommon], "apt-get update") {
		t.Fatal("repo configuration must refresh apt indexes before resolving the versioned SYCL common package")
	}
}

func TestEnsureWSLIntelRuntimeSkipsWithoutIntelGPU(t *testing.T) {
	oldDetect := wslHostHasIntelGPU
	t.Cleanup(func() { wslHostHasIntelGPU = oldDetect })
	wslHostHasIntelGPU = func(context.Context) bool { return false }
	called := false
	i := &installer{
		out: io.Discard,
		runner: func(context.Context, string, ...string) ([]byte, error) {
			called = true
			return nil, nil
		},
	}
	if err := ensureWSLIntelRuntime(context.Background(), Options{Distro: "flashserver_ubuntu"}, i); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("provisioning ran without an Intel GPU")
	}
}

func TestEnsureWSLIntelRuntimeDryRun(t *testing.T) {
	oldDetect := wslHostHasIntelGPU
	t.Cleanup(func() { wslHostHasIntelGPU = oldDetect })
	wslHostHasIntelGPU = func(context.Context) bool { return true }
	called := false
	var out bytes.Buffer
	i := &installer{
		out: &out,
		runner: func(context.Context, string, ...string) ([]byte, error) {
			called = true
			return nil, nil
		},
	}
	if err := ensureWSLIntelRuntime(context.Background(), Options{Distro: "flashserver_ubuntu", DryRun: true}, i); err != nil {
		t.Fatal(err)
	}
	if called || !strings.Contains(out.String(), "dry-run: configure Intel GPU runtime") {
		t.Fatalf("called=%v output=%q", called, out.String())
	}
}

func TestEnsureWSLIntelRuntimeRunsAndVerifiesProvisioning(t *testing.T) {
	oldDetect := wslHostHasIntelGPU
	t.Cleanup(func() { wslHostHasIntelGPU = oldDetect })
	wslHostHasIntelGPU = func(context.Context) bool { return true }
	var calls [][]string
	i := &installer{
		out: io.Discard,
		runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			return []byte("Intel GPU runtime ready\n" + wslIntelRuntimeOK + "\n"), nil
		},
	}
	if err := ensureWSLIntelRuntime(context.Background(), Options{Distro: "flashserver_ubuntu"}, i); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %v", calls)
	}
	call := calls[0]
	if len(call) < 7 || call[1] != "-d" || call[2] != "flashserver_ubuntu" || call[3] != "-u" || call[4] != "root" || call[5] != "--" || call[6] != "sh" {
		t.Fatalf("unexpected WSL invocation: %v", call)
	}
	if len(call) != 9 || call[7] != "-c" || !strings.Contains(call[8], "FLASHCLI_INTEL_RUNTIME_OK") {
		t.Fatalf("provision script not passed to shell: %v", call)
	}
}

func TestEnsureWSLIntelRuntimeRequiresVerificationMarker(t *testing.T) {
	oldDetect := wslHostHasIntelGPU
	t.Cleanup(func() { wslHostHasIntelGPU = oldDetect })
	wslHostHasIntelGPU = func(context.Context) bool { return true }
	i := &installer{
		out: io.Discard,
		runner: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("installed but sycl-ls failed\n"), nil
		},
	}
	err := ensureWSLIntelRuntime(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || !strings.Contains(err.Error(), "verification marker missing") {
		t.Fatalf("error = %v", err)
	}
}

func TestEnsureWSLIntelRuntimeSurfacesProvisioningFailure(t *testing.T) {
	oldDetect := wslHostHasIntelGPU
	t.Cleanup(func() { wslHostHasIntelGPU = oldDetect })
	wslHostHasIntelGPU = func(context.Context) bool { return true }
	i := &installer{
		out: io.Discard,
		runner: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("E: Unable to locate package intel-gpu-compute\n"), errors.New("exit status 100")
		},
	}
	err := ensureWSLIntelRuntime(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || !strings.Contains(err.Error(), "configure Intel GPU runtime") || !strings.Contains(err.Error(), "Unable to locate package") {
		t.Fatalf("error = %v", err)
	}
}
