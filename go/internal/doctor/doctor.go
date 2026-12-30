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

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// Check is one applicable host capability probe result. Checks are emitted
// only when they apply to the detected host configuration; unrelated vendor
// tools are not listed as "not found".
type Check struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Optional bool   `json:"optional,omitempty"`
	Detail   string `json:"detail"`
}

// Report is the machine-readable doctor output.
type Report struct {
	Version          string                  `json:"version,omitempty"`
	OS               string                  `json:"os,omitempty"`
	Arch             string                  `json:"arch,omitempty"`
	Python           string                  `json:"python,omitempty"`
	Checks           []Check                 `json:"checks"`
	Vendor           string                  `json:"vendor,omitempty"`
	Accel            string                  `json:"accel,omitempty"`
	RuntimeTag       string                  `json:"runtime_tag,omitempty"`
	Runtimes         []gpu.RuntimeCapability `json:"runtimes,omitempty"`
	GPUName          string                  `json:"gpu_name,omitempty"`
	Driver           string                  `json:"driver_version,omitempty"`
	Unified          bool                    `json:"unified_memory,omitempty"`
	MemoryTotalBytes int64                   `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  int64                   `json:"memory_used_bytes,omitempty"`
	MemoryFreeBytes  int64                   `json:"memory_free_bytes,omitempty"`
	EnvKey           string                  `json:"env_key,omitempty"`
	// Home and FlashcliHome are full absolute display anchors. Human-facing
	// CLI/desktop text abbreviates paths below Home with "~".
	Home         string `json:"home,omitempty"`
	FlashcliHome string `json:"flashcli_home,omitempty"`
	// Details carries verbose probe metadata shown by --verbose; JSON callers
	// always receive it.
	Details  []Check  `json:"details,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// Test seams keep doctor contract tests deterministic and platform-neutral;
// production uses the real GPU snapshot, Python probe, and tool checks.
var (
	probeSnapshot   = gpu.ProbeSnapshot
	pythonDetailFn  = pythonDetail
	pythonABIFn     = pythonABI
	runToolCheck    = check
	intelHostChecks = gpu.IntelHostChecks
)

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
// env-key suffix (packaging a bundle whose target Python differs from the
// host).
func ReportHostWithPython(goVersion, pythonOverride string) Report {
	ctx := context.Background()
	snap, snapErr := probeSnapshot(ctx)
	var devices []gpu.Device
	if snapErr == nil {
		devices = snap.Devices
	}
	info := preflight.GPUInfoFromDevices(devices)
	abi := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(pythonOverride)), "py")
	if abi == "" {
		abi = pythonABIFn()
	}

	pythonDet := pythonDetailFn()
	pythonCheck := Check{Name: "python3", OK: pythonDet != "not found", Detail: pythonDet}
	if !pythonCheck.OK {
		// The host provisions a managed Python on the first Python bundle run;
		// a missing system python3 is not a host failure.
		pythonCheck.Optional = true
		pythonCheck.Detail = "not found (auto-provisioned on first Python bundle run)"
	}
	checks := []Check{
		{Name: "flashcli-go", OK: true, Detail: goVersion},
		pythonCheck,
	}
	checks = append(checks, vendorToolChecks(info)...)
	checks = append(checks, Check{Name: "elf-inspector", OK: true, Detail: "built-in"})

	vendor, accel, runtimeTag := "", "", ""
	if info != nil {
		vendor, accel, runtimeTag = info.Vendor, info.Accel, info.RuntimeTag
		checks = append(checks, Check{
			Name: "accelerator", OK: true,
			Detail: acceleratorDetail(info),
		})
		if strings.EqualFold(strings.TrimSpace(info.Vendor), "intel") {
			for _, hc := range intelHostChecks(ctx, devices) {
				checks = append(checks, Check{Name: hc.Name, OK: hc.OK, Optional: hc.Optional, Detail: hc.Detail})
			}
		}
	} else {
		checks = append(checks, Check{
			Name: "accelerator", OK: false, Optional: true,
			Detail: "no supported accelerator (CPU/generic fallback)",
		})
	}

	envKey := preflight.HostEnvKey(info, abi)
	checks = append(checks, Check{Name: "env-key", OK: true, Detail: envKey})

	report := Report{
		Version:      goVersion,
		OS:           strings.ToLower(runtime.GOOS),
		Arch:         runtime.GOARCH,
		Python:       pythonDet,
		Checks:       checks,
		Vendor:       vendor,
		Accel:        accel,
		RuntimeTag:   runtimeTag,
		EnvKey:       envKey,
		Home:         absolutePath(paths.UserHome()),
		FlashcliHome: absolutePath(paths.Home()),
	}
	if info != nil {
		report.GPUName = info.GPUName
		report.Driver = info.Driver
		report.Unified = info.Unified
		report.Runtimes = append([]gpu.RuntimeCapability(nil), info.Runtimes...)
	}
	if len(devices) > 0 {
		selected := devices[0]
		if info != nil {
			for _, d := range devices {
				if strings.EqualFold(strings.TrimSpace(d.Vendor), info.Vendor) &&
					strings.TrimSpace(d.Name) == strings.TrimSpace(info.GPUName) &&
					strings.TrimSpace(d.DriverVersion) == strings.TrimSpace(info.Driver) {
					selected = d
					break
				}
			}
		}
		report.MemoryTotalBytes = selected.MemoryTotal
		report.MemoryUsedBytes = selected.MemoryUsed
		report.MemoryFreeBytes = selected.MemoryFree
	}
	if snapErr == nil {
		report.Details = append(report.Details, Check{
			Name: "gpu-snapshot", OK: true,
			Detail: fmt.Sprintf("%d device(s), %d runtime capability(ies)", len(snap.Devices), len(snap.Runtimes)),
		})
	} else {
		report.Details = append(report.Details, Check{
			Name: "gpu-snapshot", OK: false, Detail: snapErr.Error(),
		})
	}
	for _, c := range checks {
		if !c.OK && !c.Optional {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: %s", c.Name, c.Detail))
		}
	}
	return report
}

// vendorToolChecks probes tooling only for the detected accelerator vendor.
// Unadapted systems (CPU/unknown) do not probe unrelated vendor CLIs.
func vendorToolChecks(info *preflight.GpuInfo) []Check {
	if info == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(info.Vendor)) {
	case "nvidia":
		return []Check{
			optional("nvidia-smi", "-L"),
			optional("nvcc", "--version"),
		}
	case "amd":
		return []Check{
			optional("amd-smi", "version"),
			optional("rocminfo"),
		}
	default:
		return nil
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
	switch strings.ToLower(strings.TrimSpace(info.Vendor)) {
	case "nvidia":
		return fmt.Sprintf("nvidia %s (CUDA %s%s)", info.GPUName, tag, suffix)
	case "amd":
		return fmt.Sprintf("amd %s (ROCm %s%s)", info.Accel, tag, suffix)
	case "intel":
		name := strings.TrimSpace(info.GPUName)
		if name == "" {
			name = info.Accel
		}
		runtimeLabel := intelRuntimeLabel(info.Runtimes, tag)
		if runtimeLabel == "" {
			return fmt.Sprintf("intel %s (%s%s)", name, info.Accel, suffix)
		}
		return fmt.Sprintf("intel %s (%s, %s%s)", name, info.Accel, runtimeLabel, suffix)
	}
	return fmt.Sprintf("%s %s (%s%s)", info.Vendor, info.Accel, tag, suffix)
}

func intelRuntimeLabel(caps []gpu.RuntimeCapability, fallback string) string {
	label := func(raw string) string {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "ze":
			return "Level Zero"
		case "sycl":
			return "SYCL"
		default:
			return strings.TrimSpace(raw)
		}
	}
	if len(caps) > 0 {
		seen := map[string]bool{}
		var labels []string
		for _, cap := range caps {
			name := strings.ToLower(strings.TrimSpace(cap.Name))
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			labels = append(labels, label(name))
		}
		if len(labels) > 0 {
			return strings.Join(labels, ", ")
		}
	}
	return label(fallback)
}

func optional(name string, args ...string) Check {
	c := runToolCheck(name, args...)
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
