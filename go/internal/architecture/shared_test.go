// Package architecture contains guard tests for repository-wide rules that are
// not expressible through the type system.
package architecture_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// frontendPatterns are behaviors that must be implemented once in a shared
// package and called by both frontends. A hit means the CLI, daemon, or
// preflight adapter grew a second implementation that can drift from the
// canonical one.
var frontendPatterns = []struct {
	needle string
	owner  string
}{
	{"nvidia-smi", "internal/gpu for GPU probing"},
	{"amd-smi", "internal/gpu for GPU probing"},
	{"rocm-smi", "internal/gpu for GPU probing"},
	{"rocminfo", "internal/gpu for GPU probing"},
	{"/proc/meminfo", "internal/gpu.HostMemory for the shared compute memory probe"},
	{"/sys/fs/cgroup/memory", "internal/gpu.HostMemory for the shared compute memory probe"},
	{"/proc/cpuinfo", "internal/cpustat for the shared host CPU facts"},
	{"/proc/stat", "internal/cpustat for the shared host CPU facts"},
	{"/proc/loadavg", "internal/cpustat for the shared host CPU facts"},
	{"/sys/fs/cgroup/cpu", "internal/cpustat for the shared container CPU-limit probe"},
	{"/proc/sys/kernel/osrelease", "internal/hostinfo for shared host kernel/WSL facts"},
	{"/proc/version", "internal/hostinfo for shared host kernel/WSL facts"},
	{"/etc/flashserver/autostart", "internal/autostart for the shared autostart marker contract"},
	{`"flashserver", "autostart"`, "internal/autostart for the shared autostart marker contract"},
	{"gpu.Probe(", "gpu.ProbeHost for the authoritative cached GPU probe"},
	{"gpu.ProbeAMD(", "gpu.ProbeHost for the authoritative cached GPU probe"},
	{
		`strings.NewReplacer("/", "_", "\\", "_", ":", "_")`,
		"internal/modelrun.LogName for serve log names",
	},
	{"filepath.Walk(", "internal/host for cache size/cleanup walking"},
	{"filepath.WalkDir(", "internal/host for cache size/cleanup walking"},
	{".flashcli_download.incomplete", "internal/host for download readiness"},
}

func TestSharedLogicIsNotDuplicatedInFrontends(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	goRoot := filepath.Join(filepath.Dir(file), "..", "..")
	for _, dir := range []string{"internal/cli", "internal/server", "internal/preflight", "internal/device"} {
		root := filepath.Join(goRoot, dir)
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatalf("read %s: %v", root, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(root, name)
			blob, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			src := string(blob)
			for _, pattern := range frontendPatterns {
				if strings.Contains(src, pattern.needle) {
					t.Errorf("%s duplicates shared logic (%q); use %s", path, pattern.needle, pattern.owner)
				}
			}
		}
	}
}

// platformContracts are behaviors with one owning package across the whole Go
// host. Unlike frontendPatterns, these are not limited to CLI/server callers:
// installer, Agent, and adapter packages must also call the shared owner.
var platformContracts = []struct {
	needle string
	owner  string
}{
	{"/proc/meminfo", "gpu"},
	{"/sys/fs/cgroup/memory", "gpu"},
	{"/proc/cpuinfo", "cpustat"},
	{"/proc/stat", "cpustat"},
	{"/proc/loadavg", "cpustat"},
	{"/sys/fs/cgroup/cpu", "cpustat"},
	{"/proc/sys/kernel/osrelease", "hostinfo"},
	{"/proc/version", "hostinfo"},
	{"/etc/flashserver/autostart", "autostart"},
	{`"flashserver", "autostart"`, "autostart"},
	{`"enabled\n"`, "autostart"},
	{`"disabled\n"`, "autostart"},
	{"gpu.Probe(", "gpu"},
	{"gpu.ProbeAMD(", "gpu"},
	{"gpu.DetectAMD(", "gpu"},
}

func TestSharedPlatformContractsHaveSingleOwner(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	goRoot := filepath.Join(filepath.Dir(file), "..", "..")
	internalRoot := filepath.Join(goRoot, "internal")
	err := filepath.WalkDir(internalRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(internalRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		blob, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src := string(blob)
		for _, contract := range platformContracts {
			ownerPrefix := contract.owner + "/"
			if relSlash == contract.owner || strings.HasPrefix(relSlash, ownerPrefix) {
				continue
			}
			if strings.Contains(src, contract.needle) {
				t.Errorf("%s duplicates shared platform contract %q; use internal/%s", path, contract.needle, contract.owner)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal packages: %v", err)
	}
}
