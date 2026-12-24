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
	wrapped := fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
	tail = strings.TrimSpace(tail)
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
// progress sink. On Linux it runs interactive installers through `script` so
// uv emits its download progress bars (it disables them when stderr is a pipe).
type streamRunner struct{ stdio bool }

func (r streamRunner) Run(ctx context.Context, argv []string, env []string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	if progress.SinkFromContext(ctx) != nil && stdruntime.GOOS == "linux" {
		if script, err := exec.LookPath("script"); err == nil {
			cmd = exec.CommandContext(ctx, script, "-qefc", shellJoin(argv), "/dev/null")
			cmd.Env = append(append([]string{}, env...), "TERM=xterm-256color")
		}
	}
	out := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	errOut := &lineWriter{ctx: ctx, tail: out.tail}
	if r.stdio && progress.SinkFromContext(ctx) == nil {
		out.out = os.Stdout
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

func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

var (
	ansiRe     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	byteFracRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*([KMGTP]i?B)\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*([KMGTP]i?B)`)
)

func cleanLine(s string) string {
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

// lineWriter forwards complete output lines to the progress sink. Installer
// progress lines (for example uv's "nvidia-cudnn-cu13 104.51 MiB/620.82 MiB
// 17%") are emitted only on a new package, a 10% milestone, or after 15s so a
// terminal refresh does not flood the job log/CLI. It also keeps the last
// lines for the failure message.
type lineWriter struct {
	ctx  context.Context
	out  io.Writer
	tail *tailWriter
	mu   sync.Mutex
	buf  []byte

	lastEmit    time.Time
	lastPct     int
	lastPctAt   time.Time
	lastPkg     string
	hasProgress bool
	pending     string
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			break
		}
		raw := string(w.buf[:i])
		w.buf = w.buf[i+1:]
		w.handleLine(raw)
	}
	if len(w.buf) > 4096 {
		w.handleLine(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

func (w *lineWriter) handleLine(raw string) {
	if w.tail != nil {
		w.tail.Add(ansiRe.ReplaceAllString(raw, ""))
	}
	line := paths.ShortenText(withPercent(cleanLine(raw)))
	if line == "" {
		return
	}
	force := false
	for _, marker := range []string{"Downloaded", "Installed", "Resolved", "Building", "Built", "Using Python"} {
		if strings.Contains(line, marker) {
			force = true
			break
		}
	}
	now := time.Now()
	if !force && byteFracRe.MatchString(line) {
		pkg := strings.TrimSpace(line[:byteFracRe.FindStringIndex(line)[0]])
		pct := linePercent(line)
		if w.hasProgress && pkg == w.lastPkg && pct >= 0 && w.lastPct >= 0 &&
			pct < w.lastPct+10 && now.Sub(w.lastPctAt) < 15*time.Second {
			w.pending = line
			return
		}
		w.hasProgress = true
		w.lastPkg = pkg
		w.lastPct = pct
		w.lastPctAt = now
	} else if !force {
		if now.Sub(w.lastEmit) < 250*time.Millisecond {
			w.pending = line
			return
		}
		if !byteFracRe.MatchString(line) {
			w.hasProgress = false
			w.lastPkg = ""
			w.lastPct = -1
		}
	} else {
		w.hasProgress = false
		w.lastPkg = ""
		w.lastPct = -1
	}
	w.lastEmit = now
	w.pending = ""
	if w.out != nil {
		fmt.Fprintln(w.out, line)
	}
	progress.EmitCtx(w.ctx, "%s", line)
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
	defer w.mu.Unlock()
	rest := string(w.buf)
	line := paths.ShortenText(withPercent(cleanLine(rest)))
	w.buf = nil
	if w.tail != nil && strings.TrimSpace(rest) != "" {
		w.tail.Add(ansiRe.ReplaceAllString(rest, ""))
	}
	if line == "" {
		line = w.pending
	}
	w.pending = ""
	if line == "" {
		return
	}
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
