// Package venv creates and reuses the per-bundle Python virtualenv: a venv
// keyed by manifest python_abi + torch index + python_dependencies, with a
// fingerprint file to avoid rebuilding.
package venv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	stdruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/pythonprovision"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

// Runner executes external commands; injectable for tests.
type Runner interface {
	Run(ctx context.Context, argv []string, env []string) error
}

// errTailLines bounds the trailing output attached to a failed installer
// command. Without it a permission/network/wheel failure surfaces only as
// "exit status 1", which is useless in job logs and the desktop UI.
const errTailLines = 24

// tailWriter keeps the last errTailLines non-empty output lines.
type tailWriter struct {
	mu    sync.Mutex
	lines []string
	buf   []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexAny(t.buf, "\r\n")
		if i < 0 {
			break
		}
		t.addLocked(string(t.buf[:i]))
		t.buf = t.buf[i+1:]
	}
	if len(t.buf) > 4096 {
		t.addLocked(string(t.buf))
		t.buf = nil
	}
	return len(p), nil
}

func (t *tailWriter) addLocked(line string) {
	line = strings.TrimRight(line, " \t")
	if line == "" {
		return
	}
	t.lines = append(t.lines, line)
	if len(t.lines) > errTailLines {
		t.lines = t.lines[len(t.lines)-errTailLines:]
	}
}

// Add records an already-split line.
func (t *tailWriter) Add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addLocked(line)
}

// Flush records a trailing partial line.
func (t *tailWriter) Flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addLocked(string(t.buf))
	t.buf = nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// commandError wraps a failed command and appends the captured output tail.
func commandError(argv []string, err error, tail string) error {
	displayArgv := make([]string, len(argv))
	for i, arg := range argv {
		displayArgv[i] = paths.Display(arg)
	}
	wrapped := fmt.Errorf("%s: %w", strings.Join(displayArgv, " "), err)
	tail = strings.TrimSpace(paths.ShortenText(tail))
	if tail == "" {
		return wrapped
	}
	return fmt.Errorf("%w\n--- last output ---\n%s", wrapped, tail)
}

// ExecRunner runs commands via os/exec.
type ExecRunner struct{ Stdio bool }

// Run implements Runner.
func (e ExecRunner) Run(ctx context.Context, argv []string, env []string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	tail := &tailWriter{}
	if e.Stdio {
		cmd.Stdout = io.MultiWriter(os.Stdout, tail)
		cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	} else {
		cmd.Stdout = tail
		cmd.Stderr = tail
	}
	err := cmd.Run()
	tail.Flush()
	if err != nil {
		return commandError(argv, err, tail.String())
	}
	return nil
}

// streamRunner runs commands and forwards their output lines to the context
// progress sink. When output is captured, a platform adapter gives interactive
// installers a pseudo-terminal so uv emits its download progress bars.
type streamRunner struct{ stdio bool }

func (r streamRunner) Run(ctx context.Context, argv []string, env []string) error {
	sink := progress.SinkFromContext(ctx)
	liveOutput := r.stdio && sink == nil && terminalWriter(os.Stdout)
	out := &lineWriter{ctx: ctx, tail: &tailWriter{}, live: liveOutput}
	if r.stdio && sink == nil {
		out.out = os.Stdout
	}
	// streamRunner always pipes child output through lineWriter, including a
	// non-quiet foreground CLI run. Therefore uv never sees a terminal unless
	// this wrapper gives it a pseudo console; checking our own stderr for a TTY
	// would wrongly keep foreground run/serve on the progress-less pipe path.
	if installerOutputCaptured(r.stdio, sink != nil) {
		if used, err := runInPseudoConsole(ctx, argv, env, out); used {
			out.Flush()
			if err != nil {
				return commandError(argv, err, out.tail.String())
			}
			return nil
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	errOut := &lineWriter{ctx: ctx, tail: out.tail}
	if r.stdio && sink == nil {
		errOut.out = os.Stderr
	}
	cmd.Stdout = out
	cmd.Stderr = errOut
	err := cmd.Run()
	out.Flush()
	errOut.Flush()
	out.tail.Flush()
	if err != nil {
		return commandError(argv, err, out.tail.String())
	}
	return nil
}

// installerOutputCaptured reports whether an installer command will emit
// host-rendered output: non-quiet foreground runs and any command with a sink
// (pull renderer or flashserver/desktop job). Quiet, non-job commands keep the
// plain pipe path and only produce final summaries on failure.
func installerOutputCaptured(stdio, hasSink bool) bool { return stdio || hasSink }

// terminalWriter reports whether w is a real character-device terminal. It is
// only used to choose in-place rendering of already-captured progress; it must
// never decide whether the installer receives a pseudo console.
func terminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok || file == nil {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

var (
	ansiRe             = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	oscRe              = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	byteFracRe         = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*((?:[KMGTP]i?)?B)\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*((?:[KMGTP]i?)?B)`)
	packageProgressRe  = regexp.MustCompile(`(?:^|\s)([A-Za-z0-9_.@+/-]+)\s+([0-9]+(?:\.[0-9]+)?)\s*((?:[KMGTP]i?)?B)\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*((?:[KMGTP]i?)?B)`)
	packageCountRe     = regexp.MustCompile(`\((\d+)/(\d+)\)`)
	packagePreparedMsg = "Prepared "
)

func cleanLine(s string) string {
	s = oscRe.ReplaceAllString(s, "")
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\x1b", "")
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return r == '▸' || r == '•' || (r >= 0x2800 && r <= 0x28FF)
	})
	fields := strings.Fields(s)
	out := fields[:0]
	for _, f := range fields {
		if isProgressBar(f) {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

func isProgressBar(s string) bool {
	if len(s) < 2 {
		return false
	}
	for _, r := range s {
		switch r {
		case '-', '=', '#', '█', '░', '▰', '▱', '▌', '▐':
		default:
			return false
		}
	}
	return true
}

func withPercent(s string) string {
	if strings.Contains(s, "%") {
		return s
	}
	m := byteFracRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	done, total := byteValue(m[1], m[2]), byteValue(m[3], m[4])
	if total <= 0 {
		return s
	}
	pct := int(done*100/total + 0.5)
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("%s  %d%%", s, pct)
}

func byteValue(num, unit string) float64 {
	v, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	switch strings.ToUpper(strings.TrimSpace(unit)) {
	case "KB":
		v *= 1000
	case "MB":
		v *= 1000 * 1000
	case "GB":
		v *= 1000 * 1000 * 1000
	case "KIB":
		v *= 1024
	case "MIB":
		v *= 1024 * 1024
	case "GIB":
		v *= 1024 * 1024 * 1024
	case "TIB":
		v *= 1024 * 1024 * 1024 * 1024
	}
	return v
}

// packageTransfer is the last observed byte counters for one uv package.
type packageTransfer struct {
	done  int64
	total int64
}

// packageProgress is one aggregated frame parsed from uv's possibly very wide
// multi-package progress table.
type packageProgress struct {
	transfers  map[string]packageTransfer
	hasCount   bool
	doneCount  int
	totalCount int
}

// lineWriter forwards output to a live terminal or the progress sink. uv
// renders multi-package progress as a wide redrawn table; the writer parses
// that table into one short aggregate line (bytes, percent and package count)
// instead of echoing every frame/package. Interactive foreground output updates
// one line in place; sinks and redirected output receive sparse 10% milestones.
// It also keeps the last lines for the failure message.
type lineWriter struct {
	ctx      context.Context
	out      io.Writer
	tail     *tailWriter
	live     bool
	mu       sync.Mutex
	buf      []byte
	finished bool

	lastEmit         time.Time
	pending          string
	lastLine         string
	packages         map[string]packageTransfer
	progressLive     bool
	progressAt       time.Time
	lastReportedPct  int
	hasCount         bool
	doneCount        int
	totalCount       int
	packageStartedAt time.Time
	lastLiveSummary  string
	heartbeatMu      sync.Mutex
	heartbeatStop    chan struct{}
	heartbeatDone    chan struct{}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for {
		i, sep := nextTerminalBreak(w.buf)
		if i < 0 {
			break
		}
		raw := string(w.buf[:i])
		w.buf = w.buf[i+sep:]
		w.handleLine(raw)
	}
	if len(w.buf) > 4096 {
		w.handleLine(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

// nextTerminalBreak finds a line break or a cursor-control sequence that
// starts a new rendered frame. ConPTY repaints multi-line progress with
// absolute cursor positions instead of CR between some updates; treating those
// positions as frame boundaries keeps the existing line throttling and parser
// useful for both ConPTY and ordinary pipes. The returned sep consumes the
// separator (CR/LF byte or complete ANSI cursor sequence).
func nextTerminalBreak(buf []byte) (index, sep int) {
	for i := 0; i < len(buf); i++ {
		switch buf[i] {
		case '\r', '\n':
			return i, 1
		case 0x1b:
			if i+1 >= len(buf) {
				return -1, 0
			}
			switch buf[i+1] {
			case '[':
				j := i + 2
				for j < len(buf) && (buf[j] < 0x40 || buf[j] > 0x7e) {
					j++
				}
				if j >= len(buf) {
					return -1, 0
				}
				switch buf[j] {
				case 'H', 'f', 'G', 'A', 'B', 'E', 'F', 'd':
					return i, j - i + 1
				}
				i = j
			case ']':
				j := i + 2
				closed := false
				for j < len(buf) {
					if buf[j] == 0x07 {
						j++
						closed = true
						break
					}
					if buf[j] == 0x1b && j+1 < len(buf) && buf[j+1] == '\\' {
						j += 2
						closed = true
						break
					}
					j++
				}
				if !closed {
					return -1, 0
				}
				i = j - 1
			default:
				i++
			}
		}
	}
	return -1, 0
}

func (w *lineWriter) handleLine(raw string) {
	if w.tail != nil {
		w.tail.Add(cleanLine(raw))
	}
	cleaned := cleanLine(raw)
	now := time.Now()
	if frame, ok := parsePackageProgress(cleaned); ok {
		w.handlePackageProgress(frame, now)
		return
	}
	line := paths.ShortenText(withPercent(cleaned))
	if line == "" {
		return
	}
	if strings.HasPrefix(line, packagePreparedMsg) {
		w.completePackageProgress(now)
	}
	if w.progressLive {
		w.endLiveProgress()
	}
	if line == w.lastLine {
		return
	}
	force := false
	for _, marker := range []string{"Downloaded", "Installed", "Resolved", "Prepared", "Building", "Built", "Using Python"} {
		if strings.Contains(line, marker) {
			force = true
			break
		}
	}
	if !force && now.Sub(w.lastEmit) < 250*time.Millisecond {
		w.pending = line
		return
	}
	w.lastEmit = now
	w.pending = ""
	w.lastLine = line
	if w.out != nil {
		fmt.Fprintln(w.out, line)
	}
	progress.EmitCtx(w.ctx, "%s", line)
}

// parsePackageProgress recognizes uv's redrawn multi-package progress table.
// A frame may be wider than a terminal line and contains many byte fractions;
// those fractions are samples of packages that all belong to one aggregate
// stage, not separate log messages.
func parsePackageProgress(line string) (packageProgress, bool) {
	frame := packageProgress{transfers: map[string]packageTransfer{}}
	heading := strings.HasPrefix(line, "Preparing packages...")
	if match := packageCountRe.FindStringSubmatch(line); match != nil {
		frame.doneCount, _ = strconv.Atoi(match[1])
		frame.totalCount, _ = strconv.Atoi(match[2])
		frame.hasCount = true
	}
	for _, match := range packageProgressRe.FindAllStringSubmatch(line, -1) {
		total := int64(byteValue(match[4], match[5]) + 0.5)
		if total <= 0 {
			continue
		}
		done := int64(byteValue(match[2], match[3]) + 0.5)
		if done < 0 {
			done = 0
		}
		if done > total {
			done = total
		}
		name := strings.ToLower(match[1])
		frame.transfers[name] = packageTransfer{done: done, total: total}
	}
	if len(frame.transfers) == 0 && !heading {
		return packageProgress{}, false
	}
	return frame, true
}

func (w *lineWriter) handlePackageProgress(frame packageProgress, now time.Time) {
	if w.packages == nil {
		w.packages = map[string]packageTransfer{}
	}
	if frame.hasCount {
		w.hasCount = true
		w.doneCount = frame.doneCount
		w.totalCount = frame.totalCount
	}
	// uv first paints the heading before it has byte samples for any package.
	// Do not print a meaningless 0% line; wait for the first real transfer frame.
	if len(frame.transfers) == 0 && len(w.packages) == 0 {
		return
	}
	if w.packageStartedAt.IsZero() {
		w.packageStartedAt = now
	}
	present := make(map[string]bool, len(frame.transfers))
	for name, sample := range frame.transfers {
		w.packages[name] = sample
		present[name] = true
	}
	// uv's table lists active transfers. A previously seen package that left
	// the table has completed; keep its full bytes in the aggregate instead of
	// letting the denominator shrink and making progress jump backwards.
	for name, sample := range w.packages {
		if !present[name] && sample.done < sample.total {
			sample.done = sample.total
			w.packages[name] = sample
		}
	}
	summary, pct := w.packageProgressSummary(false)
	if w.live {
		if w.progressAt.IsZero() || now.Sub(w.progressAt) >= 100*time.Millisecond || pct >= 100 {
			w.writeLiveProgress(summary, now)
		}
		return
	}
	if w.progressAt.IsZero() || pct >= w.lastReportedPct+10 || pct < w.lastReportedPct ||
		now.Sub(w.progressAt) >= 15*time.Second || pct >= 100 {
		w.emitProgress(summary)
		w.lastReportedPct = pct
		w.progressAt = now
	}
}

func (w *lineWriter) packageProgressSummary(complete bool) (string, int) {
	var doneBytes, totalBytes int64
	for name, sample := range w.packages {
		if complete {
			sample.done = sample.total
			w.packages[name] = sample
		}
		doneBytes += sample.done
		totalBytes += sample.total
	}
	pct := 0
	if complete {
		w.doneCount = w.totalCount
		pct = 100
	} else if w.hasCount && w.totalCount > 1 {
		// With several parallel packages uv's byte aggregate only covers the
		// currently discovered/active subset; it can hit 100% before other
		// packages start. The completed-package count is monotonic, so it is
		// the progress percentage for multi-package stages.
		pct = (w.doneCount*100 + w.totalCount/2) / w.totalCount
		if pct > 99 {
			pct = 99
		}
	} else if totalBytes > 0 {
		pct = int((doneBytes*100 + totalBytes/2) / totalBytes)
		if pct > 100 {
			pct = 100
		}
	}
	parts := []string{"Preparing packages..."}
	if w.hasCount {
		parts[0] = fmt.Sprintf("Preparing packages... %d/%d", w.doneCount, w.totalCount)
	}
	if w.hasCount && w.totalCount > 1 {
		parts = append(parts, fmt.Sprintf("%d%%", pct))
		if totalBytes > 0 {
			parts = append(parts, fmt.Sprintf("%s/%s", progress.FormatBytes(doneBytes), progress.FormatBytes(totalBytes)))
		}
	} else if totalBytes > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s", progress.FormatBytes(doneBytes), progress.FormatBytes(totalBytes)))
		parts = append(parts, fmt.Sprintf("%d%%", pct))
	} else {
		parts = append(parts, fmt.Sprintf("%d%%", pct))
	}
	return strings.Join(parts, " · "), pct
}

func (w *lineWriter) writeLiveProgress(summary string, now time.Time) {
	if w.out == nil {
		return
	}
	w.lastLiveSummary = summary
	fmt.Fprintf(w.out, "\r\x1b[K%s", w.liveSummary(summary, now))
	w.progressLive = true
	w.progressAt = now
	w.startHeartbeat()
}

// progressHeartbeatInterval is a variable so the regression test can observe
// heartbeat writes without waiting a full second.
var progressHeartbeatInterval = time.Second

func (w *lineWriter) liveSummary(summary string, now time.Time) string {
	elapsed := now.Sub(w.packageStartedAt)
	if elapsed < time.Second {
		return summary
	}
	return fmt.Sprintf("%s · %ds", summary, int64(elapsed/time.Second))
}

// startHeartbeat is called with w.mu held. uv can go a long time between
// progress frames while it unpacks a large wheel. Repainting the last summary
// with host-measured elapsed time keeps a foreground terminal visibly alive
// without inventing download bytes or a higher completion percentage.
func (w *lineWriter) startHeartbeat() {
	w.heartbeatMu.Lock()
	defer w.heartbeatMu.Unlock()
	if w.heartbeatStop != nil || w.finished {
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	w.heartbeatStop = stop
	w.heartbeatDone = done
	go func() {
		defer close(done)
		ticker := time.NewTicker(progressHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				w.mu.Lock()
				if w.finished {
					w.mu.Unlock()
					return
				}
				if w.progressLive && w.live && w.out != nil && w.lastLiveSummary != "" {
					fmt.Fprintf(w.out, "\r\x1b[K%s", w.liveSummary(w.lastLiveSummary, now))
				}
				w.mu.Unlock()
			}
		}
	}()
}

func (w *lineWriter) stopHeartbeat() {
	w.heartbeatMu.Lock()
	stop, done := w.heartbeatStop, w.heartbeatDone
	w.heartbeatStop, w.heartbeatDone = nil, nil
	w.heartbeatMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (w *lineWriter) endLiveProgress() {
	if !w.progressLive {
		return
	}
	if w.out != nil {
		fmt.Fprintln(w.out)
	}
	w.progressLive = false
}

func (w *lineWriter) emitProgress(summary string) {
	if w.out != nil {
		fmt.Fprintln(w.out, summary)
	}
	progress.EmitCtx(w.ctx, "%s", summary)
}

func (w *lineWriter) completePackageProgress(now time.Time) {
	if len(w.packages) == 0 && !w.hasCount {
		return
	}
	summary, _ := w.packageProgressSummary(true)
	if w.live {
		w.writeLiveProgress(summary, now)
		w.endLiveProgress()
		w.lastReportedPct = 100
		return
	}
	if w.lastReportedPct != 100 {
		w.emitProgress(summary)
		w.lastReportedPct = 100
		w.progressAt = now
	}
}

var linePctRe = regexp.MustCompile(`(\d+)%`)

func linePercent(line string) int {
	m := linePctRe.FindStringSubmatch(line)
	if m == nil {
		return -1
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	if v > 100 {
		v = 100
	}
	return v
}

func (w *lineWriter) Flush() {
	w.mu.Lock()
	w.finished = true
	w.mu.Unlock()
	w.stopHeartbeat()
	w.mu.Lock()
	defer w.mu.Unlock()
	rest := string(w.buf)
	line := paths.ShortenText(withPercent(cleanLine(rest)))
	w.buf = nil
	if w.tail != nil && strings.TrimSpace(rest) != "" {
		w.tail.Add(cleanLine(rest))
	}
	if w.progressLive {
		w.endLiveProgress()
	}
	if line == "" {
		line = w.pending
	}
	w.pending = ""
	if line == "" || line == w.lastLine {
		return
	}
	w.lastLine = line
	if w.out != nil {
		fmt.Fprintln(w.out, line)
	}
	progress.EmitCtx(w.ctx, "%s", line)
}

// Options controls Ensure.
type Options struct {
	Force         bool
	Quiet         bool
	BasePython    string
	Runner        Runner
	SkipSetup     bool
	NoAutoInstall bool
}

// Fingerprint mirrors _manifest_fingerprint.
func Fingerprint(m *manifest.Manifest, torchIndex string) string {
	payload := map[string]any{
		"python_abi":  m.Raw["python_abi"],
		"torch_index": torchIndex,
		"deps":        m.Raw["python_dependencies"],
	}
	blob, _ := json.Marshal(payload)
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:])
}

// Ensure creates or reuses the bundle venv and returns its interpreter path.
func Ensure(ctx context.Context, runtimeID string, m *manifest.Manifest, opt Options) (string, error) {
	if opt.SkipSetup {
		return runtime.VenvPython(runtimeID)
	}
	if opt.Runner == nil {
		opt.Runner = streamRunner{stdio: !opt.Quiet}
	}
	abi, err := m.PythonABI()
	if err != nil {
		return "", err
	}
	torchIndex := TorchIndex(m)
	fp := Fingerprint(m, torchIndex)
	venv := runtime.VenvDir(runtimeID)
	fpPath := runtime.FingerprintPath(runtimeID)

	if !opt.Force {
		if existing, err := runtime.VenvPython(runtimeID); err == nil {
			// A matching fingerprint is not enough: a venv built by an older
			// host (or with a mismatched FLASHCLI_BASE_PYTHON) must be rebuilt
			// when its interpreter does not match the manifest python_abi.
			if blob, err := os.ReadFile(fpPath); err == nil && strings.TrimSpace(string(blob)) == fp && pythonMatches(existing, abi) {
				return existing, nil
			}
		}
	}

	basePython := opt.BasePython
	if basePython == "" {
		if resolved, rerr := ResolveBasePython(abi); rerr == nil {
			basePython = resolved
		} else {
			installed, ok, ierr := pythonprovision.Ensure(ctx, abi, !opt.NoAutoInstall, opt.Quiet)
			if ierr != nil {
				return "", fmt.Errorf("%w: %s", errs.Environment, ierr)
			}
			if !ok {
				return "", fmt.Errorf("%w: %s", errs.Environment, rerr)
			}
			basePython = installed
		}
	}
	if !opt.Quiet {
		progress.NoteCtx(ctx, "venv: creating %s (Python 3.%s, base %s)", paths.Display(venv), abi[1:], paths.Display(basePython))
		if _, origin, oerr := FlashcliBundleSpecOrigin(); oerr == nil {
			progress.NoteCtx(ctx, "venv: flashcli-bundle[infer] from %s", paths.Display(origin))
		}
		if torchPkg, _ := ParseTorchDependency(m.PythonDependencies()["torch"]); torchPkg != "" {
			idx := "PyPI default index"
			if torchIndex != "" {
				idx = mirror.TorchIndexURL(torchIndex)
			}
			progress.NoteCtx(ctx, "venv: torch %s from %s", torchPkg, idx)
		}
	}
	inst, err := SelectInstaller(ctx, opt)
	if err != nil {
		return "", err
	}
	if !opt.Quiet {
		if inst.UV != "" {
			progress.NoteCtx(ctx, "venv: installer uv (%s)", paths.Display(inst.UV))
		} else {
			progress.NoteCtx(ctx, "venv: installer pip (FLASHCLI_VENV_BACKEND=pip)")
		}
	}
	if err := os.RemoveAll(venv); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(venv), 0o755); err != nil {
		return "", err
	}
	if err := inst.CreateVenv(ctx, basePython, venv); err != nil {
		return "", err
	}
	python, err := runtime.VenvPython(runtimeID)
	if err != nil {
		return "", fmt.Errorf("venv created but no interpreter under %s", venv)
	}
	if want := abi[0:1] + "." + abi[1:]; !pythonMatches(python, abi) {
		return "", fmt.Errorf("%w: venv interpreter %s is not Python %s (python_abi=%s); set FLASHCLI_BASE_PYTHON/FLASHCLI_PY%s_BIN or remove %s",
			errs.Environment, python, want, abi, abi, venv)
	}
	if inst.UV == "" {
		_ = inst.Runner.Run(ctx, []string{python, "-m", "pip", "install", "-q", "--upgrade", "pip"}, inst.env())
	}
	for _, args := range installSpecs(m, torchIndex, opt.Quiet) {
		if err := installSpecWithCacheFallback(ctx, inst, python, args); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(runtime.Dir(runtimeID), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(fpPath, []byte(fp+"\n"), 0o644); err != nil {
		return "", err
	}
	return python, nil
}

// installSpecWithCacheFallback installs one spec, retrying with caching
// disabled when uv reports a corrupt cached wheel. A crash can leave a
// partially written wheel in the uv cache; without this retry every install
// keeps failing with "Invalid Wheel-Version" even though the wheel on disk is
// valid.
func installSpecWithCacheFallback(ctx context.Context, inst *Installer, python string, args []string) error {
	err := inst.Install(ctx, python, args)
	if err == nil || !isCorruptWheelCacheError(err) {
		return err
	}
	progress.Warn("venv: uv cache contains a corrupt wheel (%s); retrying without cache", firstLine(err.Error()))
	if retryErr := inst.InstallNoCache(ctx, python, args); retryErr != nil {
		return retryErr
	}
	return nil
}

func isCorruptWheelCacheError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid wheel-version") ||
		strings.Contains(msg, "wheel is invalid") ||
		strings.Contains(msg, "invalid wheel")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		s = s[:159] + "…"
	}
	return s
}

// installSpecs returns backend-neutral pip-style argument lists (no
// interpreter prefix): each begins with -q when quiet, then index/package args.
func installSpecs(m *manifest.Manifest, torchIndex string, quiet bool) [][]string {
	base := func(extra ...string) []string {
		args := []string{}
		if quiet {
			args = append(args, "-q")
		}
		return append(args, extra...)
	}
	var plan [][]string
	spec, err := FlashcliBundleSpec()
	if err != nil {
		spec = "flashcli-bundle[infer]"
	}
	plan = append(plan, base(append(mirror.PipExtraArgs(), spec)...))

	torchPkg, _ := ParseTorchDependency(m.PythonDependencies()["torch"])
	if torchPkg != "" {
		args := base()
		if torchIndex != "" {
			args = append(args, "--index-url", mirror.TorchIndexURL(torchIndex))
		}
		args = append(args, torchPkg)
		plan = append(plan, args)
	}
	if deps := pipDependencies(m); len(deps) > 0 {
		plan = append(plan, base(append(mirror.PipExtraArgs(), deps...)...))
	}
	return plan
}

// InstallPlan returns the pip install commands for the bundle venv (pip
// backend). uv uses installSpecs via Installer.Install.
func InstallPlan(python string, m *manifest.Manifest, torchIndex string, quiet bool) [][]string {
	var out [][]string
	for _, args := range installSpecs(m, torchIndex, quiet) {
		out = append(out, append([]string{python, "-m", "pip", "install"}, args...))
	}
	return out
}

func pipDependencies(m *manifest.Manifest) []string {
	py := m.PythonDependencies()
	raw, ok := py["pip"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ParseTorchDependency mirrors parse_torch_dependency: (spec, index).
func ParseTorchDependency(value any) (string, string) {
	switch v := value.(type) {
	case nil:
		return "", ""
	case bool:
		if !v {
			return "", ""
		}
		return "torch", ""
	case map[string]any:
		pkg := strings.TrimSpace(fmt.Sprintf("%v", v["package"]))
		if pkg == "" || pkg == "<nil>" {
			pkg = "torch"
		}
		idx := strings.TrimSpace(fmt.Sprintf("%v", v["index"]))
		if idx == "<nil>" {
			idx = ""
		}
		return pkg, idx
	case string:
		s := strings.TrimSpace(v)
		switch strings.ToLower(s) {
		case "", "skip", "none", "false":
			return "", ""
		}
		return s, ""
	}
	return "torch", ""
}

var cudaTagRe = regexp.MustCompile(`release\s+([0-9]+)\.([0-9]+)`)

// TorchIndex mirrors bundle_torch_index (explicit index, else detected tag).
func TorchIndex(m *manifest.Manifest) string {
	pkg, idx := ParseTorchDependency(m.PythonDependencies()["torch"])
	if idx != "" && !strings.EqualFold(idx, "auto") {
		return idx
	}
	if override := strings.TrimSpace(os.Getenv("FLASHCLI_TORCH_INDEX")); override != "" {
		return override
	}
	if pkg == "" {
		// torch:false keeps the historical fingerprint value. The index is not
		// installed, but changing it here would rebuild existing bundle venvs.
		return torchIndexForTag(detectCudaTag())
	}
	if info := preflight.DetectGPU(); info != nil {
		if strings.EqualFold(info.Vendor, "amd") {
			return preflight.TorchIndexForRuntime("amd", info.RuntimeTag)
		}
		if strings.EqualFold(info.Vendor, "intel") {
			return preflight.TorchIndexForRuntime("intel", info.RuntimeTag)
		}
		if strings.TrimSpace(info.CudaTag) != "" {
			return torchIndexForTag(info.CudaTag)
		}
	}
	return torchIndexForTag(detectCudaTag())
}

func torchIndexForTag(tag string) string {
	if tag == "128" || tag == "130" {
		return "cu128"
	}
	return "cu124"
}

func detectCudaTag() string {
	if tag := strings.TrimSpace(os.Getenv("FLASHCLI_CUDA_TAG")); tag != "" {
		return tag
	}
	out, err := exec.Command("nvcc", "--version").Output()
	if err == nil {
		if mm := cudaTagRe.FindStringSubmatch(string(out)); mm != nil {
			ver := mm[1] + "." + mm[2]
			switch {
			case ver >= "12.8":
				return "128"
			case ver >= "12.4":
				return "124"
			}
		}
	}
	return "124"
}

// pythonMatches reports whether pyBin is CPython <abi> (e.g. "310" -> 3.10).
func pythonMatches(pyBin, abi string) bool {
	out, err := exec.Command(pyBin, "-c", "import sys; print(f'{sys.version_info[0]}.{sys.version_info[1]}')").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == abi[0:1]+"."+abi[1:]
}

// ResolveBasePython resolves a host interpreter for the bundle python_abi.
// Every candidate is version-checked: a generic python3 (e.g. 3.12) must never
// silently build a venv for a bundle that declared python_abi=310.
func ResolveBasePython(abi string) (string, error) {
	pythonprovision.LoadEnvFile()
	want := abi[0:1] + "." + abi[1:]
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_PY" + abi + "_BIN")); v != "" {
		if pythonMatches(v, abi) {
			return v, nil
		}
		return "", fmt.Errorf("FLASHCLI_PY%s_BIN=%s is not Python %s (python_abi=%s)", abi, v, want, abi)
	}
	if p, ok := pythonprovision.Resolve(abi); ok && pythonMatches(p, abi) {
		return p, nil
	}
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_BASE_PYTHON")); v != "" {
		if pythonMatches(v, abi) {
			return v, nil
		}
		return "", fmt.Errorf("FLASHCLI_BASE_PYTHON=%s is not Python %s (python_abi=%s)", v, want, abi)
	}
	names := []string{"python" + want, "python" + abi[1:], "python3"}
	if stdruntime.GOOS == "windows" {
		// Resolve the py launcher first; bare python may be a Store stub.
		if py, err := exec.LookPath("py"); err == nil {
			out, oerr := exec.Command(py, "-"+want, "-c", "import sys; print(sys.executable)").Output()
			if oerr == nil {
				path := strings.TrimSpace(string(out))
				if path != "" && pythonMatches(path, abi) {
					return path, nil
				}
			}
		}
		names = append([]string{"python"}, names...)
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && pythonMatches(path, abi) {
			return path, nil
		}
	}
	return "", fmt.Errorf("no Python %s interpreter found for python_abi=%s "+
		"(set FLASHCLI_PY%s_BIN or FLASHCLI_BASE_PYTHON)", want, abi, abi)
}
