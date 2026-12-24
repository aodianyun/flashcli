// Package doctor reports host capabilities relevant to running bundles.
package doctor

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// Check is one host capability probe result.
type Check struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Optional bool   `json:"optional,omitempty"`
	Detail   string `json:"detail"`
}

// Report is the machine-readable doctor output.
type Report struct {
	Checks     []Check `json:"checks"`
	Vendor     string  `json:"vendor,omitempty"`
	Accel      string  `json:"accel,omitempty"`
	RuntimeTag string  `json:"runtime_tag,omitempty"`
	EnvKey     string  `json:"env_key,omitempty"`
	// Home and FlashcliHome are full absolute display anchors. Human-facing
	// CLI/desktop text abbreviates paths below Home with "~".
	Home         string `json:"home,omitempty"`
	FlashcliHome string `json:"flashcli_home,omitempty"`
}

// Run probes the host for the tools flashcli needs.
func Run(goVersion string) []Check {
	return ReportHost(goVersion).Checks
}

// ReportHost probes the host and returns the accelerator/env-key summary used
// by the CLI (and by bundle packaging scripts through `doctor --json`).
func ReportHost(goVersion string) Report {
	return ReportHostWithPython(goVersion, "")
}

// ReportHostWithPython is ReportHost with an explicit python_abi for the
// env-key suffix (packaging a bundle whose target Python differs from the host).
func ReportHostWithPython(goVersion, pythonOverride string) Report {
	info := preflight.DetectGPU()
	abi := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(pythonOverride)), "py")
	if abi == "" {
		abi = pythonABI()
	}

	pythonDet := pythonDetail()
	checks := []Check{
		{Name: "flashcli-go", OK: true, Detail: goVersion},
		{Name: "python3", OK: pythonDet != "not found", Detail: pythonDet},
		optional("nvidia-smi", "-L"),
		optional("nvcc", "--version"),
		optional("amd-smi", "version"),
		optional("rocminfo"),
		{Name: "elf-inspector", OK: true, Detail: "built-in"},
	}

	vendor, accel, runtimeTag := "", "", ""
	if info != nil {
		vendor, accel, runtimeTag = info.Vendor, info.Accel, info.RuntimeTag
		checks = append(checks, Check{
			Name: "accelerator", OK: true,
			Detail: acceleratorDetail(info),
		})
	} else {
		checks = append(checks, Check{
			Name: "accelerator", OK: false, Optional: true,
			Detail: "no supported accelerator (CPU/generic fallback)",
		})
	}

	envKey := preflight.HostEnvKey(info, abi)
	checks = append(checks, Check{Name: "env-key", OK: true, Detail: envKey})

	return Report{
		Checks:       checks,
		Vendor:       vendor,
		Accel:        accel,
		RuntimeTag:   runtimeTag,
		EnvKey:       envKey,
		Home:         absolutePath(paths.UserHome()),
		FlashcliHome: absolutePath(paths.Home()),
	}
}

func absolutePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func acceleratorDetail(info *preflight.GpuInfo) string {
	tag := info.RuntimeTag
	suffix := ""
	if info.Unified {
		suffix = ", unified memory"
	}
	if strings.EqualFold(info.Vendor, "nvidia") {
		return fmt.Sprintf("nvidia %s (CUDA %s%s)", info.GPUName, tag, suffix)
	}
	if strings.EqualFold(info.Vendor, "amd") {
		return fmt.Sprintf("amd %s (ROCm %s%s)", info.Accel, tag, suffix)
	}
	return fmt.Sprintf("%s %s (%s%s)", info.Vendor, info.Accel, tag, suffix)
}

func optional(name string, args ...string) Check {
	c := check(name, args...)
	c.Optional = true
	return c
}

func check(name string, args ...string) Check {
	path, err := exec.LookPath(name)
	if err != nil {
		return Check{Name: name, OK: false, Detail: "not found"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return Check{Name: name, OK: false, Detail: "probe timed out"}
	}
	detail := ansiRe.ReplaceAllString(string(out), "")
	detail = strings.TrimSpace(strings.SplitN(detail, "\n", 2)[0])
	if err != nil && detail == "" {
		return Check{Name: name, OK: false, Detail: "found (probe failed): " + err.Error()}
	}
	return Check{Name: name, OK: true, Detail: detail}
}

var (
	pyVersionRe = regexp.MustCompile(`(?i)Python\s+([0-9]+)\.([0-9]+)`)
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
)

func pythonCommands() [][]string {
	cmds := [][]string{{"python3", "--version"}, {"python", "--version"}}
	if runtime.GOOS == "windows" {
		cmds = append(cmds, []string{"py", "-3", "--version"})
	}
	return cmds
}

func pythonDetail() string {
	for _, argv := range pythonCommands() {
		if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err == nil {
			line := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
			if line != "" {
				return line
			}
		}
	}
	return "not found"
}

func pythonABI() string {
	for _, argv := range pythonCommands() {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err != nil {
			continue
		}
		if abi := abiFromVersion(string(out)); abi != "" {
			return abi
		}
	}
	return ""
}

// abiFromVersion renders "Python 3.12.3" as "312" (and "Python 3.9.18" as
// "39"). The ABI is the concatenation of major and minor with no padding.
func abiFromVersion(raw string) string {
	m := pyVersionRe.FindStringSubmatch(raw)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}
