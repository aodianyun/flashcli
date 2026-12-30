// Package setup installs and configures flashserver.
package setup

import (
	"context"
	"fmt"
	"os"
	"runtime"
)

// Env is the detected installation environment.
type Env struct {
	OS   string
	Arch string
	WSL  bool
}

// Step is one installation action shown by --dry-run.
type Step struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Command     []string `json:"command,omitempty"`
}

// Detect inspects the current host.
func Detect(_ context.Context) Env {
	// Detection is deliberately platform-only: the default Windows backend is
	// native and must never probe or require WSL. The WSL backend checks its
	// own prerequisites when selected explicitly.
	return Env{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// EffectiveBackend resolves auto to the platform default.
func EffectiveBackend(env Env, requested string) string {
	if requested != "" && requested != "auto" {
		return requested
	}
	return "native"
}

// Plan returns the ordered installation plan for env and backend.
func Plan(env Env, backend string) ([]Step, error) {
	backend = EffectiveBackend(env, backend)
	switch backend {
	case "native":
		if env.OS == "windows" {
			return []Step{
				{Name: "install", Description: "install flashcli and flashserver binaries for the current user"},
				{Name: "configure", Description: "write per-user flashserver config and client API URL"},
				{Name: "agent", Description: "install the per-user logon control agent"},
				{Name: "start", Description: "start the control agent and flashserver"},
				{Name: "health", Description: "check local flashserver health"},
			}, nil
		}
		if env.OS != "linux" {
			return nil, fmt.Errorf("native backend is only available on Linux and Windows")
		}
		return []Step{
			{Name: "install", Description: "install flashcli and flashserver binaries"},
			{Name: "configure", Description: "write flashserver config and local token"},
			{Name: "service", Description: "install flashserver systemd service"},
			{Name: "start", Description: "enable and start flashserver"},
			{Name: "health", Description: "check local flashserver health"},
		}, nil
	case "wsl":
		if env.OS != "windows" {
			return nil, fmt.Errorf("wsl backend is only available on Windows")
		}
		return []Step{
			{Name: "check-wsl2", Description: "check WSL2 availability"},
			{Name: "ensure-distro", Description: "ensure the Ubuntu WSL distribution", Command: []string{"wsl.exe", "--install", "-d", "Ubuntu", "--no-launch"}},
			{Name: "enable-systemd", Description: "enable systemd in the WSL distribution"},
			{Name: "install", Description: "install flashcli and flashserver inside WSL"},
			{Name: "intel-runtime", Description: "provision and verify Intel GPU compute + SYCL runtime inside WSL when Intel is the selected accelerator"},
			{Name: "configure", Description: "write flashserver config and systemd inside WSL"},
			{Name: "start", Description: "enable and start flashserver inside WSL"},
			{Name: "startup", Description: "create a Windows logon task for WSL"},
			{Name: "health", Description: "check flashserver health via localhost"},
		}, nil
	default:
		return nil, fmt.Errorf("unknown backend %q (use auto, native, or wsl)", backend)
	}
}

func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return executableDirOf(exe)
}
