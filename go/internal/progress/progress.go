// Package progress is the unified, concise status reporter for the Go host.
//
// Design (not a port of the old tqdm output): one aggregated status line per
// stage — e.g. weights shows "files done/total", total bytes and speed — rather
// than one bar per file. On a TTY the line updates in place; on a non-TTY it
// prints sparse milestones. quiet (-q / FLASHCLI_QUIET) suppresses everything
// except warnings.
package progress

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Update is one structured progress update for embedders (flashserver jobs).
// Percent is -1 when the total is not known yet.
type Update struct {
	Stage      string
	Detail     string
	Percent    int
	Written    int64
	Total      int64
	FilesDone  int
	FilesTotal int
	// SpeedBPS is the most recently sampled transfer rate (bytes/second);
	// 0 while the rate is not known yet.
	SpeedBPS float64
	Done     bool
}

// Sink receives progress updates. It must not block for long.
type Sink func(Update)

type sinkKey struct{}

// WithSink attaches a progress sink to ctx. Packages that already take a
// context (bundle sync and weights download) report structured progress.
func WithSink(ctx context.Context, sink Sink) context.Context {
	if ctx == nil || sink == nil {
		return ctx
	}
	return context.WithValue(ctx, sinkKey{}, sink)
}

// SinkFromContext returns the sink attached by WithSink, if any.
func SinkFromContext(ctx context.Context) Sink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(sinkKey{}).(Sink)
	return sink
}

var (
	mu    sync.Mutex
	out   io.Writer = os.Stderr
	quiet bool
	tty   bool
)

func init() {
	if fi, err := os.Stderr.Stat(); err == nil {
		tty = fi.Mode()&os.ModeCharDevice != 0
	}
}

// SetQuiet enables/disables status output (warnings still print).
func SetQuiet(q bool) { mu.Lock(); quiet = q; mu.Unlock() }

// SetOutput redirects status output (tests/embedding).
func SetOutput(w io.Writer) { mu.Lock(); out = w; mu.Unlock() }

// IsQuiet reports whether status output is suppressed.
func IsQuiet() bool { mu.Lock(); defer mu.Unlock(); return quiet }

// Note prints a one-line status (`  • msg`) unless quiet.
func Note(format string, args ...any) {
	if IsQuiet() {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintf(out, "  • %s\n", fmt.Sprintf(format, args...))
}

// EmitCtx sends a detail update to a context sink without printing it.
func EmitCtx(ctx context.Context, format string, args ...any) {
	if sink := SinkFromContext(ctx); sink != nil {
		sink(Update{Stage: "note", Detail: fmt.Sprintf(format, args...), Percent: -1})
	}
}

// NoteCtx is Note plus a structured update for a context sink. When a sink is
// attached the sink owns rendering (CLI renderer or flashserver job event) so
// the message is not also printed through the global progress writer.
func NoteCtx(ctx context.Context, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if SinkFromContext(ctx) != nil {
		EmitCtx(ctx, "%s", msg)
		return
	}
	Note("%s", msg)
}

// Warn always prints a warning line to stderr.
func Warn(format string, args ...any) {
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintf(out, "  ! %s\n", fmt.Sprintf(format, args...))
}

// FormatBytes humanizes a byte count (KiB/MiB/GiB).
func FormatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1024*1024*1024))
	}
}

// Stage is one aggregated progress stage (e.g. weights).
type Stage struct {
	name   string
	detail string
	start  time.Time

	smu        sync.Mutex
	written    int64
	totalBytes int64
	filesDone  int
	filesTotal int
	last       time.Time
	lastPct    int
	done       bool

	// Windowed transfer rate: bytes since the last sample over its elapsed
	// time, refreshed at most once per second so the value tracks the current
	// throughput instead of the whole-run average.
	speedBPS     float64
	speedAt      time.Time
	speedWritten int64

	sink    Sink
	sinkPct int
	sinkAt  time.Time
}

// Start begins a stage and prints its header line.
func Start(name, detail string) *Stage {
	return StartWithSink(name, detail, nil)
}

// StartWithSink begins a stage and also forwards structured updates to sink.
func StartWithSink(name, detail string, sink Sink) *Stage {
	s := &Stage{name: name, detail: detail, start: time.Now(), last: time.Now(), sink: sink, sinkPct: -1}
	if IsQuiet() || sink != nil {
		// A sink consumer (CLI renderer / flashserver job event) owns the
		// display; the global terminal renderer must not duplicate it.
		return s
	}
	mu.Lock()
	defer mu.Unlock()
	if tty {
		fmt.Fprintf(out, "\r\033[K")
	}
	if detail != "" {
		fmt.Fprintf(out, "▸ %s  %s\n", name, detail)
	} else {
		fmt.Fprintf(out, "▸ %s\n", name)
	}
	return s
}

// Totals sets the expected file count and total bytes (0 = unknown).
func (s *Stage) Totals(files int, bytes int64) {
	if s == nil {
		return
	}
	s.smu.Lock()
	s.filesTotal = files
	s.totalBytes = bytes
	s.smu.Unlock()
	s.render(false)
	s.emit(true)
}

// Add records bytes transferred (current file).
func (s *Stage) Add(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.smu.Lock()
	s.written += int64(n)
	s.sampleSpeedLocked()
	s.smu.Unlock()
	s.render(false)
	s.emit(false)
}

// sampleSpeedLocked refreshes s.speedBPS from the bytes added since the last
// sample. Callers hold smu.
func (s *Stage) sampleSpeedLocked() {
	now := time.Now()
	if s.speedAt.IsZero() {
		s.speedAt, s.speedWritten = now, s.written
		return
	}
	elapsed := now.Sub(s.speedAt)
	if elapsed < time.Second {
		return
	}
	delta := s.written - s.speedWritten
	if delta < 0 {
		delta = 0
	}
	s.speedBPS = float64(delta) / elapsed.Seconds()
	s.speedAt, s.speedWritten = now, s.written
}

// speedLocked returns the current rate, falling back to the run average until
// the first window has elapsed. Callers hold smu.
func (s *Stage) speedLocked() float64 {
	if s.speedBPS > 0 {
		return s.speedBPS
	}
	if sec := time.Since(s.start).Seconds(); sec >= 1 && s.written >= 1<<20 {
		return float64(s.written) / sec
	}
	return 0
}

// FileDone marks one file complete.
func (s *Stage) FileDone() {
	if s == nil {
		return
	}
	s.smu.Lock()
	s.filesDone++
	s.smu.Unlock()
	s.render(false)
	s.emit(false)
}

// Done finishes the stage with a concise summary.
func (s *Stage) Done() {
	if s == nil {
		return
	}
	s.smu.Lock()
	if s.done {
		s.smu.Unlock()
		return
	}
	s.done = true
	s.smu.Unlock()
	s.emit(true)
	if IsQuiet() || s.sink != nil {
		return
	}
	s.smu.Lock()
	written, files := s.written, s.filesDone
	s.smu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if tty {
		fmt.Fprintf(out, "\r\033[K")
	}
	elapsed := time.Since(s.start)
	summary := FormatBytes(written)
	if files > 0 {
		summary = fmt.Sprintf("%d file(s), %s", files, summary)
	}
	avg := ""
	if sec := elapsed.Seconds(); sec >= 1 && written > 0 {
		avg = "  " + FormatRate(float64(written)/sec)
	}
	fmt.Fprintf(out, "✓ %s  %s  (%s%s)\n", s.name, summary, elapsed.Round(time.Second), avg)
}

func (s *Stage) emit(force bool) {
	if s == nil || s.sink == nil {
		return
	}
	s.smu.Lock()
	written, total := s.written, s.totalBytes
	filesDone, filesTotal := s.filesDone, s.filesTotal
	speed := s.speedLocked()
	done := s.done
	pct := -1
	switch {
	case total > 0:
		pct = int(written * 100 / total)
	case filesTotal > 0:
		pct = filesDone * 100 / filesTotal
	}
	// Bytes can be fully transferred before post-download work finishes
	// (assembling part files, verifying checksums). Keep 99% visible until the
	// stage is actually done so the UI does not look stuck at 100%.
	if !done && pct >= 100 {
		pct = 99
	}
	if !force && pct == s.sinkPct && time.Since(s.sinkAt) < time.Second {
		s.smu.Unlock()
		return
	}
	s.sinkPct = pct
	s.sinkAt = time.Now()
	detail := s.detail
	s.smu.Unlock()
	s.sink(Update{
		Stage: s.name, Detail: detail, Percent: pct,
		Written: written, Total: total,
		FilesDone: filesDone, FilesTotal: filesTotal,
		SpeedBPS: speed,
		Done:     done,
	})
}

func (s *Stage) render(final bool) {
	if IsQuiet() || s == nil || s.sink != nil {
		return
	}
	s.smu.Lock()
	written, totalBytes := s.written, s.totalBytes
	filesDone, filesTotal := s.filesDone, s.filesTotal
	speed := s.speedLocked()
	s.smu.Unlock()

	pct := 0
	if totalBytes > 0 {
		pct = int(written * 100 / totalBytes)
	} else if filesTotal > 0 {
		pct = filesDone * 100 / filesTotal
	}

	if tty {
		mu.Lock()
		fmt.Fprintf(out, "\r\033[K  %s  %s", s.head(), s.parts(written, totalBytes, filesDone, filesTotal, speed))
		mu.Unlock()
		return
	}
	// Non-TTY: print milestones (each 10%) at most every 15s, plus final.
	s.smu.Lock()
	if !final && pct/10 == s.lastPct/10 && time.Since(s.last) < 15*time.Second {
		s.smu.Unlock()
		return
	}
	s.lastPct = pct
	s.last = time.Now()
	s.smu.Unlock()
	mu.Lock()
	fmt.Fprintf(out, "  %s\n", s.parts(written, totalBytes, filesDone, filesTotal, speed))
	mu.Unlock()
}

func (s *Stage) head() string {
	if s.detail != "" {
		return s.name + ": " + trim(s.detail)
	}
	return s.name
}

func (s *Stage) parts(written, totalBytes int64, filesDone, filesTotal int, speed float64) string {
	parts := []string{}
	if filesTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d files", filesDone, filesTotal))
	}
	if totalBytes > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s", FormatBytes(written), FormatBytes(totalBytes)))
	} else {
		parts = append(parts, FormatBytes(written))
	}
	if speed > 0 {
		parts = append(parts, FormatRate(speed))
	}
	return strings.Join(parts, "  ")
}

// FormatRate humanizes a transfer rate, e.g. "1.8 MiB/s".
func FormatRate(bps float64) string {
	if bps <= 0 {
		return ""
	}
	return FormatBytes(int64(bps)) + "/s"
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 48 {
		return s[:47] + "…"
	}
	return s
}
