package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/doctor"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestDoctorHumanReportAbbreviatesHomeAnchors(t *testing.T) {
	home := paths.UserHome()
	report := doctor.Report{
		Version: "test", OS: "windows", Arch: "amd64", Python: "Python 3.12.3",
		Vendor: "intel", Accel: "xelp", GPUName: "Intel(R) UHD Graphics 730", RuntimeTag: "ze",
		Runtimes: []gpu.RuntimeCapability{{Name: "ze"}}, Unified: true,
		EnvKey: "xelp-ze-windows-x86_64-py312", Home: home, FlashcliHome: paths.Home(),
		Checks: []doctor.Check{
			{Name: "flashcli-go", OK: true, Detail: "test"},
			{Name: "accelerator", OK: true, Detail: "intel Intel(R) UHD Graphics 730 (xelp, Level Zero, unified memory)"},
		},
	}
	var out bytes.Buffer
	if writeDoctorReport(&out, report, false) {
		t.Fatal("a report with no required failures must not be marked failed")
	}
	text := out.String()
	for _, want := range []string{"Host", "Accelerator", "Checks", "home     ~", "xelp", "Level Zero", "xelp-ze-windows-x86_64-py312"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	if home != "" && home != "/" && strings.Contains(text, home) {
		t.Fatalf("human output leaked the absolute user home %q: %q", home, text)
	}
	if strings.Contains(text, "nvidia-smi") || strings.Contains(text, "amd-smi") {
		t.Fatalf("intel report must not list unrelated vendor tools:\n%s", text)
	}
}

func TestDoctorHumanReportWarningsAndVerbose(t *testing.T) {
	report := doctor.Report{
		Version:  "test",
		Checks:   []doctor.Check{{Name: "python3", OK: false, Detail: "not found"}},
		Details:  []doctor.Check{{Name: "gpu-snapshot", OK: true, Detail: "1 device(s)"}},
		Warnings: []string{"python3: not found"},
	}
	var out bytes.Buffer
	if !writeDoctorReport(&out, report, false) {
		t.Fatal("required failure must return failed")
	}
	if !strings.Contains(out.String(), "Warnings") || !strings.Contains(out.String(), "python3: not found") {
		t.Fatalf("warnings missing:\n%s", out.String())
	}
	var verbose bytes.Buffer
	writeDoctorReport(&verbose, report, true)
	if !strings.Contains(verbose.String(), "[detail]") || !strings.Contains(verbose.String(), "gpu-snapshot") {
		t.Fatalf("verbose details missing:\n%s", verbose.String())
	}
}
