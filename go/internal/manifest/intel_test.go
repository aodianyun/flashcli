package manifest

import (
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/preflight"
)

func intelManifestData(envs map[string]any) map[string]any {
	return map[string]any{
		"format": Format, "format_version": 4, "protocol_version": 1, "name": "intel-demo",
		"defaults": map[string]any{
			"python_abi": "312",
			"entry": map[string]any{
				"run":   map[string]any{"kind": "python", "module": "run", "attr": "RunEngine"},
				"serve": map[string]any{"kind": "python", "module": "serve", "attr": "ServeEngine"},
			},
		},
		"environments": envs,
	}
}

func TestIntelFallbackCompatibilityAndBroadFallback(t *testing.T) {
	data := intelManifestData(map[string]any{
		"xelpg-ze-windows-x86_64-py312": map[string]any{
			"runtime": "runtime/xelpg-ze-windows-x86_64-py312",
			"match": map[string]any{
				"vendor": "intel", "accel": []any{"xelp", "xelpg"}, "runtime": "ze",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
		"generic-windows": map[string]any{
			"runtime": "runtime/generic-windows",
			"match":   map[string]any{"os": "windows", "arch": "x86_64", "python_abi": "312"},
		},
	})
	m, err := LoadData(data, "/tmp/intel-demo")
	if err != nil {
		t.Fatal(err)
	}
	// Exact host key wins.
	if got, err := m.ResolveEnvKey("xelpg-ze-windows-x86_64-py312"); err != nil || got != "xelpg-ze-windows-x86_64-py312" {
		t.Fatalf("exact = %q, %v", got, err)
	}
	// Explicit cross-arch compatibility.
	if got, err := m.ResolveEnvKey("xelp-ze-windows-x86_64-py312"); err != nil || got != "xelpg-ze-windows-x86_64-py312" {
		t.Fatalf("cross-arch = %q, %v", got, err)
	}
	// Broad OS/ABI fallback remains valid for an unadapted host key; a host
	// that matches the more specific Intel constraints still prefers them.
	if got, err := m.ResolveEnvKey("cpu-windows-x86_64-py312"); err != nil || got != "generic-windows" {
		t.Fatalf("broad fallback = %q, %v", got, err)
	}
	if got, err := m.ResolveEnvKey("intel-unknown-windows-x86_64-py312"); err != nil || got != "generic-windows" {
		t.Fatalf("unknown vendor broad fallback = %q, %v", got, err)
	}
}

func TestIntelRuntimeCapabilityMatching(t *testing.T) {
	data := intelManifestData(map[string]any{
		"xelp-ze-windows-x86_64-py312": map[string]any{
			"runtime": "runtime/xelp-ze-windows-x86_64-py312",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "ze",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
		"xelp-sycl-windows-x86_64-py312": map[string]any{
			"runtime": "runtime/xelp-sycl-windows-x86_64-py312",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "sycl", "runtime_min": "2026.2",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
	})
	m, err := LoadData(data, "/tmp/intel-demo")
	if err != nil {
		t.Fatal(err)
	}
	// The host key names ze as its primary runtime, but the host also exposes
	// sycl 2026.2 in its capability set.
	key, err := m.ResolveEnvKey("xelp-ze-windows-x86_64-py312",
		preflight.RuntimeCapability{Name: "ze"},
		preflight.RuntimeCapability{Name: "sycl", Version: "2026.2"})
	if err != nil || key != "xelp-ze-windows-x86_64-py312" {
		t.Fatalf("exact with caps = %q, %v", key, err)
	}
	// A host that only advertises ze must not match the sycl-only environment.
	onlySycl := intelManifestData(map[string]any{
		"xelp-sycl-windows-x86_64-py312": map[string]any{
			"runtime": "runtime/xelp-sycl-windows-x86_64-py312",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "sycl",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
	})
	mm, err := LoadData(onlySycl, "/tmp/intel-demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mm.ResolveEnvKey("xelp-ze-windows-x86_64-py312", preflight.RuntimeCapability{Name: "ze"}); err == nil {
		t.Fatal("ze-only host must not select a sycl environment")
	}
}

func TestIntelRuntimeMinOverlapValidation(t *testing.T) {
	data := intelManifestData(map[string]any{
		"a": map[string]any{
			"runtime": "runtime/a",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "sycl", "runtime_min": "2026.2",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
		"b": map[string]any{
			"runtime": "runtime/b",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "sycl", "runtime_min": "2025.1",
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
	})
	if _, err := LoadData(data, "/tmp/intel-demo"); err == nil || !strings.Contains(err.Error(), "ambiguous fallback") {
		t.Fatalf("runtime_min overlapping fallback error = %v", err)
	}
}

func TestIntelRuntimeMinValidation(t *testing.T) {
	data := intelManifestData(map[string]any{
		"xelp-sycl-windows-x86_64-py312": map[string]any{
			"runtime": "runtime/xelp-sycl-windows-x86_64-py312",
			"match": map[string]any{
				"vendor": "intel", "accel": "xelp", "runtime": "sycl", "runtime_min": []any{"2026.2"},
				"os": "windows", "arch": "x86_64", "python_abi": "312",
			},
		},
	})
	if _, err := LoadData(data, "/tmp/intel-demo"); err == nil || !strings.Contains(err.Error(), "runtime_min") {
		t.Fatalf("runtime_min list validation error = %v", err)
	}
}
