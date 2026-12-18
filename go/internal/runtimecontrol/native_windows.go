//go:build windows

package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/aodianyun/flashcli/go/internal/winjob"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	errorAccessDenied              = 5
)

var (
	nativeKernel32           = syscall.NewLazyDLL("kernel32.dll")
	nativeOpenProcess        = nativeKernel32.NewProc("OpenProcess")
	nativeGetExitCodeProcess = nativeKernel32.NewProc("GetExitCodeProcess")
	nativeCloseHandle        = nativeKernel32.NewProc("CloseHandle")
	nativeGetLastError       = nativeKernel32.NewProc("GetLastError")
)

type nativeAdapter struct {
	opts NativeAdapterOptions

	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
	job  *winjob.Job
}

// NewNativeAdapter returns the Windows adapter that runs one native
// flashserver process for the current user. It never invokes wsl.exe.
func NewNativeAdapter(opts NativeAdapterOptions) (Adapter, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return nil, errors.New("native Windows adapter requires a state directory")
	}
	if strings.TrimSpace(opts.Service) == "" {
		opts.Service = "flashserver"
	}
	if strings.TrimSpace(opts.FlashserverBin) == "" {
		opts.FlashserverBin = "flashserver.exe"
	}
	dir, err := filepath.Abs(opts.StateDir)
	if err != nil {
		return nil, err
	}
	opts.StateDir = dir
	return &nativeAdapter{opts: opts}, nil
}

func (a *nativeAdapter) pidFile() string {
	return filepath.Join(a.opts.StateDir, "flashserver.pid")
}

func (a *nativeAdapter) autostartFile() string {
	if home := strings.TrimSpace(a.opts.Home); home != "" {
		return filepath.Join(home, "flashserver", "autostart")
	}
	return filepath.Join(a.opts.StateDir, "autostart")
}

func (a *nativeAdapter) logPath() string {
	if strings.TrimSpace(a.opts.LogPath) != "" {
		return a.opts.LogPath
	}
	return filepath.Join(a.opts.StateDir, "logs", "flashserver.log")
}

func (a *nativeAdapter) readPID() int {
	data, err := os.ReadFile(a.pidFile())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func (a *nativeAdapter) writePID(pid int) error {
	if err := os.MkdirAll(a.opts.StateDir, 0o755); err != nil {
		return err
	}
	tmp := a.pidFile() + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, a.pidFile())
}

func (a *nativeAdapter) clearPID(pid int) {
	if pid <= 0 || a.readPID() != pid {
		return
	}
	_ = os.Remove(a.pidFile())
}

func nativeProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := nativeOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		if errno, _, _ := nativeGetLastError.Call(); errno == errorAccessDenied {
			return true
		}
		return false
	}
	defer nativeCloseHandle.Call(h)
	var code uint32
	ok, _, _ := nativeGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if ok == 0 {
		return false
	}
	return code == stillActive
}

func (a *nativeAdapter) Installed(context.Context) (bool, error) {
	if !fileExists(a.opts.FlashserverBin) {
		return false, nil
	}
	if strings.TrimSpace(a.opts.ConfigPath) != "" && !fileExists(a.opts.ConfigPath) {
		return false, nil
	}
	return true, nil
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (a *nativeAdapter) Active(context.Context) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	pid := a.readPID()
	if pid > 0 && nativeProcessAlive(pid) {
		return true, nil
	}
	if pid > 0 {
		a.clearPID(pid)
	}
	return false, nil
}

func (a *nativeAdapter) Start(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pid := a.readPID(); pid > 0 && nativeProcessAlive(pid) {
		return nil
	}
	if !fileExists(a.opts.FlashserverBin) {
		return fmt.Errorf("flashserver binary not found: %s", a.opts.FlashserverBin)
	}
	if strings.TrimSpace(a.opts.ConfigPath) != "" && !fileExists(a.opts.ConfigPath) {
		return fmt.Errorf("flashserver config not found: %s", a.opts.ConfigPath)
	}
	if err := os.MkdirAll(filepath.Dir(a.logPath()), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(a.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	args := []string{}
	if strings.TrimSpace(a.opts.ConfigPath) != "" {
		args = append(args, "--config", a.opts.ConfigPath)
	}
	cmd := exec.Command(a.opts.FlashserverBin, args...)
	cmd.Dir = filepath.Dir(a.opts.FlashserverBin)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	env := os.Environ()
	if home := strings.TrimSpace(a.opts.Home); home != "" {
		env = setEnv(env, "FLASHCLI_HOME", home)
	}
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start flashserver: %w", err)
	}
	_ = logFile.Close()
	pid := cmd.Process.Pid
	// Own the daemon and every model process it spawns in a kill-on-close Job
	// Object. Stopping the Agent or daemon tears down the entire tree.
	var job *winjob.Job
	if created, jerr := winjob.New(true); jerr == nil {
		if aerr := created.Assign(pid); aerr == nil {
			job = created
		} else {
			_ = created.Close()
		}
	}
	if err := a.writePID(pid); err != nil {
		if job != nil {
			_ = job.Terminate()
			_ = job.Close()
		}
		_ = killNativeTree(pid)
		_, _ = cmd.Process.Wait()
		return err
	}
	done := make(chan struct{})
	a.cmd = cmd
	a.done = done
	a.job = job
	go func() {
		_ = cmd.Wait()
		if job != nil {
			_ = job.Close()
		}
		close(done)
		a.mu.Lock()
		if a.cmd == cmd {
			a.cmd = nil
			a.done = nil
			a.job = nil
		}
		a.clearPID(pid)
		a.mu.Unlock()
	}()
	return nil
}

func setEnv(env []string, key, value string) []string {
	prefix := strings.ToUpper(key) + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

func nativeTaskkill() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "taskkill.exe")
		if fileExists(p) {
			return p
		}
	}
	return "taskkill.exe"
}

func killNativeTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	cmd := exec.Command(nativeTaskkill(), "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
	return nil
}

func waitNativeExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !nativeProcessAlive(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !nativeProcessAlive(pid)
}

func (a *nativeAdapter) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	pid := a.readPID()
	cmd := a.cmd
	done := a.done
	job := a.job
	if job != nil {
		_ = job.Terminate()
	} else if pid > 0 && nativeProcessAlive(pid) {
		_ = killNativeTree(pid)
	}
	if pid > 0 && nativeProcessAlive(pid) {
		if !waitNativeExit(pid, 15*time.Second) {
			return fmt.Errorf("flashserver process %d did not exit", pid)
		}
	}
	if job != nil {
		_ = job.Close()
		a.job = nil
	}
	if cmd != nil && done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	if pid > 0 {
		a.clearPID(pid)
	}
	a.cmd = nil
	a.done = nil
	return nil
}

func (a *nativeAdapter) Restart(ctx context.Context) error {
	if err := a.Stop(ctx); err != nil {
		return err
	}
	return a.Start(ctx)
}

func (a *nativeAdapter) Autostart(context.Context) (bool, error) {
	data, err := os.ReadFile(a.autostartFile())
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read autostart marker: %w", err)
	}
	return strings.TrimSpace(strings.ToLower(string(data))) == "enabled", nil
}

func (a *nativeAdapter) SetAutostart(_ context.Context, enabled bool) error {
	path := a.autostartFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	value := "disabled\n"
	if enabled {
		value = "enabled\n"
	}
	return os.WriteFile(path, []byte(value), 0o644)
}

// StartIfEnabled is called by the Agent after it has loaded its control file;
// the Agent itself always starts at logon, while flashserver starts only when
// its independent autostart setting is enabled.
func (a *nativeAdapter) StartIfEnabled(ctx context.Context) error {
	installed, err := a.Installed(ctx)
	if err != nil || !installed {
		return err
	}
	enabled, err := a.Autostart(ctx)
	if err != nil || !enabled {
		return err
	}
	return a.Start(ctx)
}

// CloseHost is a no-op for the native Windows adapter: there is no WSL host to
// terminate.
func (a *nativeAdapter) CloseHost(context.Context) error { return nil }

func (a *nativeAdapter) Logs(_ context.Context, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	f, err := os.Open(a.logPath())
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
	const window = 256 * 1024
	off := info.Size() - window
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
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if off > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return strings.Join(lines, "\n"), nil
}
