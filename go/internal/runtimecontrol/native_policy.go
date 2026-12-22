package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// normalizeNativeAdapterOptions validates and fills defaults for the native
// adapter options. The Windows constructor calls it; keeping the policy here
// lets shared tests exercise the contract with explicit options.
func normalizeNativeAdapterOptions(opts NativeAdapterOptions) (NativeAdapterOptions, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return opts, errors.New("native Windows adapter requires a state directory")
	}
	if strings.TrimSpace(opts.Service) == "" {
		opts.Service = "flashserver"
	}
	if strings.TrimSpace(opts.FlashserverBin) == "" {
		opts.FlashserverBin = "flashserver.exe"
	}
	dir, err := filepath.Abs(opts.StateDir)
	if err != nil {
		return opts, err
	}
	opts.StateDir = dir
	return opts, nil
}

func nativeAutostartFile(home, stateDir string) string {
	if home := strings.TrimSpace(home); home != "" {
		return filepath.Join(home, "flashserver", "autostart")
	}
	return filepath.Join(stateDir, "autostart")
}

func nativeStartOnceFile(home, stateDir string) string {
	if home := strings.TrimSpace(home); home != "" {
		return filepath.Join(home, "flashserver", "start-once")
	}
	return filepath.Join(stateDir, "start-once")
}

func nativeLogFile(logPath, stateDir string) string {
	if strings.TrimSpace(logPath) != "" {
		return logPath
	}
	return filepath.Join(stateDir, "logs", "flashserver.log")
}

func parsePID(data []byte) int {
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func readPIDFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return parsePID(data)
}

// verifyRecordedPID returns the recorded PID only while it is alive and still
// belongs to the configured executable. A reused PID is stale state, not proof
// that this adapter's daemon is running.
func verifyRecordedPID(pid int, alive func(int) bool, matches func(int) (bool, error), clear func(int)) (int, error) {
	if pid <= 0 {
		return 0, nil
	}
	if !alive(pid) {
		clear(pid)
		return 0, nil
	}
	owned, err := matches(pid)
	if err != nil {
		return 0, fmt.Errorf("verify recorded flashserver process %d: %w", pid, err)
	}
	if !owned {
		clear(pid)
		return 0, nil
	}
	return pid, nil
}

func readNativeAutostart(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read autostart marker: %w", err)
	}
	return strings.TrimSpace(strings.ToLower(string(data))) == "enabled", nil
}

func writeNativeAutostart(path string, enabled bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	value := "disabled\n"
	if enabled {
		value = "enabled\n"
	}
	return os.WriteFile(path, []byte(value), 0o644)
}

// runStartIfEnabled applies the Agent-start policy: an installed runtime starts
// only when its autostart preference is enabled or a one-shot start-once
// request is pending. The one-shot marker is consumed only after a successful
// start.
func runStartIfEnabled(
	ctx context.Context,
	installed func(context.Context) (bool, error),
	autostart func(context.Context) (bool, error),
	startOnce func() bool,
	start func(context.Context) error,
	consumeStartOnce func(),
) error {
	ok, err := installed(ctx)
	if err != nil || !ok {
		return err
	}
	enabled, err := autostart(ctx)
	if err != nil {
		return err
	}
	once := startOnce()
	if !enabled && !once {
		return nil
	}
	if err := start(ctx); err != nil {
		return err
	}
	if once {
		consumeStartOnce()
	}
	return nil
}

const nativeLogWindow = 256 * 1024

func formatLogTail(data []byte, truncated bool, tail int) string {
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if truncated && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return strings.Join(lines, "\n")
}

func readNativeLog(path string, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := info.Size() - nativeLogWindow
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, 0); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return formatLogTail(data, off > 0, tail), nil
}
