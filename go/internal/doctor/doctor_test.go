package doctor

import (
	"strings"
	"testing"
)

func TestRunProbes(t *testing.T) {
	checks := Run("1.2.3")
	if len(checks) == 0 {
		t.Fatal("no checks")
	}
	if checks[0].Name != "flashcli-go" || !checks[0].OK || checks[0].Detail != "1.2.3" {
		t.Fatalf("first check = %+v", checks[0])
	}
	names := map[string]bool{}
	for _, c := range checks {
		names[c.Name] = true
		if c.Name == "" || c.Detail == "" {
			t.Fatalf("incomplete check: %+v", c)
		}
	}
	for _, want := range []string{"python3", "nvidia-smi", "nvcc", "amd-smi", "elf-inspector", "accelerator", "env-key"} {
		if !names[want] {
			t.Fatalf("missing probe %q", want)
		}
	}
}

func TestReportHostPythonABIOverride(t *testing.T) {
	report := ReportHostWithPython("test", "310")
	if !strings.HasSuffix(report.EnvKey, "-py310") {
		t.Fatalf("env key = %q, want -py310 suffix", report.EnvKey)
	}
	if report.Checks == nil {
		t.Fatal("checks must be populated")
	}
}
