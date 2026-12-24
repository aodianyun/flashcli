// Package modelrun supervises `flashcli serve` child processes for the resident
// scheduler (flashserver): port allocation, health checks, logging, and stop
// behavior live here.
package modelrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LogName is the serve log file name for a bundle ref. The serve child and the
// daemon log endpoint share it so they never disagree about sanitization.
func LogName(refStr string) string {
	return LogNameSuffix(refStr, "")
}

// LogNameSuffix is LogName with an extra suffix (for example ".smoke") before
// the extension.
func LogNameSuffix(refStr, suffix string) string {
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(refStr) + suffix + ".log"
}

// TailLines returns the last n lines of a log file. Used by the daemon log
// endpoint and the serve launcher; only the tail window is read.
func TailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const window = 256 * 1024
	off := info.Size() - window
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	blob, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	all := strings.Split(strings.TrimRight(string(blob), "\n"), "\n")
	if off > 0 && len(all) > 0 {
		all = all[1:] // drop the partial first line
	}
	if n > len(all) {
		n = len(all)
	}
	return all[len(all)-n:], nil
}

// WaitHealthy polls a serve child until it reports healthy, exits, or the
// timeout elapses. It is shared by the Manager and application model starts so
// readiness always means the same thing. onLog receives new log tail lines.
func WaitHealthy(ctx context.Context, proc ServeProcess, timeout time.Duration, onLog func(string)) error {
	deadline := time.Now().Add(timeout)
	lastLog := ""
	for {
		if onLog != nil {
			if line := strings.TrimSpace(proc.LastLog()); line != "" && line != lastLog {
				lastLog = line
				onLog(line)
			}
		}
		if err := proc.Healthy(ctx); err == nil {
			return nil
		}
		if !proc.Running() {
			if detail := strings.TrimSpace(proc.LastLog()); detail != "" {
				return fmt.Errorf("serve process exited: %s", detail)
			}
			return errors.New("serve process exited")
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout after %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// ServeProcess is one `flashcli serve` child process.
type ServeProcess interface {
	Ref() string
	Endpoint() string
	PID() int
	Healthy(context.Context) error
	Running() bool
	// LastLog returns the tail of the child's log (empty when unavailable).
	LastLog() string
	Stop(context.Context) error
}

// Launcher starts a serve process for a bundle ref on a loopback port.
type Launcher interface {
	Start(context.Context, string, int) (ServeProcess, error)
}

// OptionLauncher is implemented by launchers that accept per-model options.
type OptionLauncher interface {
	StartWithOptions(context.Context, string, LoadOptions) (ServeProcess, error)
}

// mergeEnv overlays key=value entries, replacing any existing value for the
// same key so CUDA_VISIBLE_DEVICES cannot be shadowed by the parent process.
func mergeEnv(base, overlay []string) []string {
	if len(overlay) == 0 {
		return base
	}
	blocked := map[string]bool{}
	for _, entry := range overlay {
		if key, _, ok := strings.Cut(entry, "="); ok {
			blocked[key] = true
		}
	}
	out := make([]string, 0, len(base)+len(overlay))
	for _, entry := range base {
		if key, _, ok := strings.Cut(entry, "="); ok && blocked[key] {
			continue
		}
		out = append(out, entry)
	}
	return append(out, overlay...)
}

// LoadOptions carries the per-model host, port and manifest serve flags.
type LoadOptions struct {
	Host  string
	Port  int
	Flags []string
	// Env overrides the child environment (for example CUDA_VISIBLE_DEVICES and
	// FLASHCLI_RUNTIME_ENV_KEY for scheduler placement). Later entries win.
	Env []string
}

// FlashcliLauncher starts `flashcli serve` as a separate process. It is kept
// for standalone CLI compatibility and tests; flashserver uses
// ModelserveLauncher so it no longer ships or locates a second CLI binary.
type FlashcliLauncher struct {
	Bin        string
	Host       string
	PublicHost string
	LogDir     string
	ExtraEnv   []string
}

// ResolveBin resolves the flashcli binary from an explicit path,
// FLASHCLI_BIN, or PATH.
func ResolveBin(bin string) (string, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = strings.TrimSpace(os.Getenv("FLASHCLI_BIN"))
	}
	if bin == "" {
		var err error
		bin, err = exec.LookPath("flashcli")
		if err != nil {
			return "", fmt.Errorf("flashcli binary not found (set FLASHCLI_BIN): %w", err)
		}
	}
	return bin, nil
}

// Start starts a serve process on the given port.
func (l FlashcliLauncher) Start(ctx context.Context, refStr string, port int) (ServeProcess, error) {
	return l.StartWithOptions(ctx, refStr, LoadOptions{Port: port})
}

// StartWithOptions starts a serve process with per-model options and logs.
func (l FlashcliLauncher) StartWithOptions(ctx context.Context, refStr string, opts LoadOptions) (ServeProcess, error) {
	bin, err := ResolveBin(l.Bin)
	if err != nil {
		return nil, err
	}
	return startServeProcess(bin, "serve", l.Host, l.PublicHost, l.LogDir, l.ExtraEnv, refStr, opts)
}

// ModelserveLauncher starts the current flashserver executable in its internal
// `modelserve` child mode. The child is still a separate process with its own
// process group/Job Object, but there is only one executable to install.
type ModelserveLauncher struct {
	// Bin is the flashserver executable to re-exec. Empty uses os.Executable().
	Bin        string
	Host       string
	PublicHost string
	LogDir     string
	ExtraEnv   []string
}

// Start starts a modelserve child on the given port.
func (l ModelserveLauncher) Start(ctx context.Context, refStr string, port int) (ServeProcess, error) {
	return l.StartWithOptions(ctx, refStr, LoadOptions{Port: port})
}

// StartWithOptions starts a modelserve child with per-model options and logs.
func (l ModelserveLauncher) StartWithOptions(ctx context.Context, refStr string, opts LoadOptions) (ServeProcess, error) {
	bin := strings.TrimSpace(l.Bin)
	if bin == "" {
		var err error
		bin, err = os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve flashserver executable: %w", err)
		}
	}
	return startServeProcess(bin, "modelserve", l.Host, l.PublicHost, l.LogDir, l.ExtraEnv, refStr, opts)
}

func startServeProcess(bin, command, defaultHost, defaultPublicHost, logDir string, extraEnv []string, refStr string, opts LoadOptions) (ServeProcess, error) {
	hostAddr := strings.TrimSpace(opts.Host)
	if hostAddr == "" {
		hostAddr = defaultHost
	}
	if hostAddr == "" {
		hostAddr = "127.0.0.1"
	}
	publicHost := defaultPublicHost
	if publicHost == "" {
		if hostAddr == "0.0.0.0" || hostAddr == "::" || hostAddr == "[::]" {
			publicHost = "127.0.0.1"
		} else {
			publicHost = hostAddr
		}
	}
	args := []string{command, refStr, "--host", hostAddr, "--port", strconv.Itoa(opts.Port)}
	args = append(args, opts.Flags...)
	cmd := exec.Command(bin, args...)
	// Give the child its own process group/session. Stopping a model must never
	// be able to signal the daemon that supervises it, and the daemon's own
	// shutdown must not have to guess which descendants belong to a model.
	configureChildProcess(cmd)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.Env = mergeEnv(cmd.Env, opts.Env)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	logPath := ""
	var logFile *os.File
	if logDir != "" {
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			return nil, err
		}
		name := LogName(refStr)
		logPath = filepath.Join(logDir, name)
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		cmd.Stdout = f
		cmd.Stderr = f
		logFile = f
	}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, err
	}
	// The child inherited the handle at Start; close the parent's copy so the
	// log file is not held open (Windows temp-dir cleanup cannot delete it).
	if logFile != nil {
		_ = logFile.Close()
	}
	p := &process{
		ref: refStr, cmd: cmd, port: opts.Port, logPath: logPath,
		endpoint: "http://" + publicHost + ":" + strconv.Itoa(opts.Port),
		client:   &http.Client{Timeout: 5 * time.Second},
		done:     make(chan struct{}),
	}
	p.attachTreeJob()
	go func() {
		p.waitErr = cmd.Wait()
		if p.job != nil {
			_ = p.job.Close()
		}
		close(p.done)
	}()
	return p, nil
}

type treeJob interface {
	Terminate() error
	Close() error
}

type process struct {
	ref     string
	cmd     *exec.Cmd
	port    int
	client  *http.Client
	logPath string
	done    chan struct{}
	waitErr error
	job     treeJob

	endpointMu sync.Mutex
	endpoint   string
}

func (p *process) Ref() string { return p.ref }

// Endpoint returns the model endpoint, including any port the child reported.
func (p *process) Endpoint() string {
	p.endpointMu.Lock()
	defer p.endpointMu.Unlock()
	return p.endpoint
}

func (p *process) setEndpoint(endpoint string) {
	p.endpointMu.Lock()
	p.endpoint = endpoint
	p.endpointMu.Unlock()
}

// adoptReportedEndpoint switches to the endpoint a native serve child reported
// ("native-exec serve: http://host:port"). Native http backends choose their
// own port, so the allocated port cannot be assumed.
func (p *process) adoptReportedEndpoint() {
	if u := endpointFromLog(p.LastLog()); u != "" && u != p.Endpoint() {
		p.setEndpoint(u)
	}
}

// PID returns the child pid (0 before start).
func (p *process) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Running reports whether the child has not exited yet.
func (p *process) Running() bool {
	if p.done == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// LastLog returns the last non-empty line written by the child.
func (p *process) LastLog() string {
	if p.logPath == "" {
		return ""
	}
	f, err := os.Open(p.logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	const tail = 4096
	off := info.Size() - tail
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, 0); err != nil {
		return ""
	}
	blob := make([]byte, info.Size()-off)
	if _, err := f.Read(blob); err != nil && !errors.Is(err, os.ErrClosed) && err.Error() != "EOF" {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(blob)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// RouteKey identifies one gated HTTP route reported by the serve host.
type RouteKey struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// ServeHealth is the admission snapshot published on the child's /health.
// ActiveTasks counts running gated tasks; QueueDepth counts tasks waiting for
// a slot (including background jobs admitted by the serve host).
type ServeHealth struct {
	State         string     `json:"state"`
	Idle          bool       `json:"idle"`
	InFlight      int        `json:"in_flight_requests"`
	ActiveTasks   int        `json:"active_tasks"`
	QueueDepth    int        `json:"queue_depth"`
	QueueMax      int        `json:"queue_max"`
	GatedRoutes   []RouteKey `json:"gated_routes"`
	InferenceBusy bool       `json:"inference_busy"`
}

// HealthReporter is implemented by serve processes whose /health exposes the
// admission snapshot. Native/script backends may not implement it.
type HealthReporter interface {
	Health(ctx context.Context) (ServeHealth, error)
}

// Health reads the serve host admission snapshot from /health.
func (p *process) Health(ctx context.Context) (ServeHealth, error) {
	p.adoptReportedEndpoint()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Endpoint()+"/health", nil)
	if err != nil {
		return ServeHealth{}, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return ServeHealth{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ServeHealth{}, fmt.Errorf("/health HTTP %d", resp.StatusCode)
	}
	var health ServeHealth
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		return ServeHealth{}, err
	}
	if health.ActiveTasks == 0 && health.InferenceBusy {
		// Older serve hosts only published the boolean.
		health.ActiveTasks = 1
	}
	if health.State == "" && health.ActiveTasks == 0 && health.QueueDepth == 0 && health.InFlight == 0 {
		health.State = "idle"
	}
	return health, nil
}

// Healthy probes /health then /healthz (native backends).
func (p *process) Healthy(ctx context.Context) error {
	p.adoptReportedEndpoint()
	var lastErr error
	for _, path := range []string{"/health", "/healthz"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Endpoint()+path, nil)
		if err != nil {
			return err
		}
		resp, err := p.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		lastErr = fmt.Errorf("%s HTTP %d", path, resp.StatusCode)
	}
	return lastErr
}

// interruptGrace is how long the child gets to exit after SIGINT before SIGKILL.
const interruptGrace = 15 * time.Second

// reapGrace bounds waiting for the child to be reaped after SIGKILL. A child
// stuck in an uninterruptible driver call ignores SIGKILL until that call
// returns, so waiting forever would keep the model's loading latch (and the
// scheduler's start) blocked for as long as the driver hangs.
var reapGrace = 10 * time.Second

// errChildNotReaped reports that a killed child did not exit within reapGrace.
var errChildNotReaped = errors.New("serve process did not exit after SIGKILL")

// Stop interrupts the child, kills it after interruptGrace or when ctx ends, and
// waits at most reapGrace for it to be reaped.
func (p *process) Stop(ctx context.Context) error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	if p.job != nil {
		_ = p.job.Terminate()
	} else {
		_ = interruptChild(p.cmd.Process)
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(interruptGrace):
	case <-ctx.Done():
	}
	if p.job != nil {
		_ = p.job.Terminate()
	} else {
		_ = killChild(p.cmd.Process)
	}
	if err := waitReaped(p.done, reapGrace); err != nil {
		return fmt.Errorf("%w (pid %d)", err, p.cmd.Process.Pid)
	}
	return nil
}

// waitReaped waits for the child's Wait() to finish, bounded by grace. Callers
// report the timeout instead of blocking: the process cannot be reaped while the
// kernel holds it, and the daemon must stay usable.
func waitReaped(done <-chan struct{}, grace time.Duration) error {
	select {
	case <-done:
		return nil
	case <-time.After(grace):
		return errChildNotReaped
	}
}

// endpointFromLog extracts the endpoint printed by `flashcli serve` for native
// backends: "native-exec serve: http://127.0.0.1:1234 (no Python)".
func endpointFromLog(line string) string {
	const marker = "native-exec serve:"
	idx := strings.Index(line, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[idx+len(marker):])
	if i := strings.IndexAny(rest, " \t\r\n"); i >= 0 {
		rest = rest[:i]
	}
	if !strings.HasPrefix(rest, "http://") && !strings.HasPrefix(rest, "https://") {
		return ""
	}
	return strings.TrimRight(rest, "/")
}

// HealthyEndpoint probes /health then /healthz on an already running model.
func HealthyEndpoint(ctx context.Context, endpoint string) error {
	if strings.TrimSpace(endpoint) == "" {
		return errors.New("empty model endpoint")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for _, path := range []string{"/health", "/healthz"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+path, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		lastErr = fmt.Errorf("%s HTTP %d", path, resp.StatusCode)
	}
	return lastErr
}

// PortAvailable reports whether a TCP port can be bound on loopback.
// Model children bind loopback, so this is the availability contract callers
// (and the Windows firewall-safe tests) need.
func PortAvailable(port int) bool {
	// Child model servers bind loopback, and loopback-only probing also avoids
	// Windows firewall prompts when tests exercise this helper.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// FreePort asks the OS for a free loopback TCP port.
func FreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
