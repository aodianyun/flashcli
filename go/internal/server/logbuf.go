package server

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	logRingMax    = 2000
	logFileMax    = 4 << 20 // rotate at 4 MiB
	logKeepTail   = 2000
	logTimeLayout = "2006/01/02 15:04:05"
)

var (
	logRingMu  sync.Mutex
	logRing    []string
	logRingAt  []time.Time
	logFile    *os.File
	logPath    string
	logWritten int64
	logSubs    = map[chan string]struct{}{}
)

type ringWriter struct{}

// LogWriter is the daemon log destination: stderr/journald plus the in-memory
// (and persisted) ring. Every physical line gets the same timestamp prefix, so
// direct log lines and standard-library log lines render uniformly.
func LogWriter() io.Writer {
	return io.MultiWriter(stampedWriter{w: os.Stderr}, LogSink())
}

// init routes the standard library logger (used by this package and the
// daemon entrypoint) to the unified writer. Explicit calls in Run/main remain
// idempotent and keep the intent visible at the entrypoints.
func init() {
	log.SetFlags(log.LstdFlags)
	log.SetOutput(LogWriter())
}

type stampedWriter struct {
	w io.Writer
}

func (s stampedWriter) Write(p []byte) (int, error) {
	text := strings.TrimSuffix(string(p), "\n")
	if text == "" {
		return len(p), nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = stampLogLine(line)
	}
	if _, err := io.WriteString(s.w, strings.Join(lines, "\n")+"\n"); err != nil {
		return 0, err
	}
	return len(p), nil
}

// stampLogLine adds the standard timestamp unless the line already begins with
// one (for example a line produced by the standard library logger).
func stampLogLine(line string) string {
	if len(line) >= len(logTimeLayout) {
		if _, err := time.Parse(logTimeLayout, line[:len(logTimeLayout)]); err == nil {
			return line
		}
	}
	return time.Now().Format(logTimeLayout) + " " + line
}

// serverLogf writes one normalized line through the standard logger, which
// reaches stderr/journald and the ring via LogWriter.
func serverLogf(format string, args ...any) {
	log.Printf(format, args...)
}

// serverLogln writes an already-formatted line through the standard logger.
func serverLogln(args ...any) {
	log.Println(args...)
}

func (ringWriter) Write(p []byte) (int, error) {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		line = stampLogLine(line)
		now := time.Now()
		logRing = append(logRing, line)
		logRingAt = append(logRingAt, now)
		for ch := range logSubs {
			select {
			case ch <- line:
			default: // slow subscriber: drop rather than block logging
			}
		}
		if logFile != nil {
			if _, err := logFile.WriteString(line + "\n"); err != nil {
				_ = logFile.Close()
				logFile = nil
			} else {
				logWritten += int64(len(line) + 1)
			}
		}
	}
	if len(logRingAt) != len(logRing) {
		// Keep the timestamp slice aligned with the line ring even if a test
		// (or an older build) replaced one of them directly.
		aligned := make([]time.Time, len(logRing))
		if offset := len(logRing) - len(logRingAt); offset >= 0 {
			copy(aligned[offset:], logRingAt)
		} else {
			copy(aligned, logRingAt[-offset:])
		}
		logRingAt = aligned
	}
	if len(logRing) > logRingMax {
		drop := len(logRing) - logRingMax
		logRing = append([]string(nil), logRing[drop:]...)
		logRingAt = append([]time.Time(nil), logRingAt[drop:]...)
	}
	rotateLogLocked()
	return len(p), nil
}

// InitLogFile persists the service log so the 日志 page still shows earlier
// activity after a daemon restart. It loads the existing tail back into the
// ring and rotates oversized files (one .1 backup is kept).
func InitLogFile(path string) {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
	logPath = ""
	logWritten = 0
	if strings.TrimSpace(path) == "" {
		logRing = nil
		logRingAt = nil
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		logRing = nil
		logRingAt = nil
		return
	}
	rotateIfNeeded(path)
	logPath = path
	seedLogRingLocked(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	if info, err := f.Stat(); err == nil {
		logWritten = info.Size()
	}
	logFile = f
}

// LogFilePath returns the persisted service log path (empty when persistence
// is not initialized).
func LogFilePath() string {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	return logPath
}

// LogFileHandle returns the open persisted service log, or nil when persistence
// is not initialized. The daemon passes it to debug.SetCrashOutput so unhandled
// panics and fatal runtime errors land in the same file as the service log
// instead of only on stderr.
func LogFileHandle() *os.File {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	return logFile
}

func seedLogRingLocked(path string) {
	blob, err := os.ReadFile(path)
	if err != nil || len(blob) == 0 {
		logRing = nil
		logRingAt = nil
		return
	}
	lines := strings.Split(strings.TrimRight(string(blob), "\n"), "\n")
	if len(lines) > logKeepTail {
		lines = lines[len(lines)-logKeepTail:]
	}
	logRing = append([]string(nil), lines...)
	// Seeded lines predate this process. Leave their timestamps at the zero
	// value so a "since" query cannot mistake them for new output.
	logRingAt = make([]time.Time, len(lines))
}

func rotateIfNeeded(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() < logFileMax {
		return
	}
	_ = os.Remove(path + ".1")
	_ = os.Rename(path, path+".1")
}

func rotateLogLocked() {
	if logFile == nil || logPath == "" || logWritten < logFileMax {
		return
	}
	_ = logFile.Close()
	logFile = nil
	logWritten = 0
	_ = os.Remove(logPath + ".1")
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	logFile = f
}

// LogSink returns a writer that keeps the most recent daemon log lines for the
// local console and persists them to the initialized log file.
func LogSink() io.Writer { return ringWriter{} }

// SubscribeLogs streams new service-log lines to WebSocket clients.
func SubscribeLogs() (<-chan string, func()) {
	ch := make(chan string, 256)
	logRingMu.Lock()
	logSubs[ch] = struct{}{}
	logRingMu.Unlock()
	return ch, func() {
		logRingMu.Lock()
		if _, ok := logSubs[ch]; ok {
			delete(logSubs, ch)
			close(ch)
		}
		logRingMu.Unlock()
	}
}

func serverLogLines(n int) []string {
	return serverLogLinesSince(n, 0)
}

// logRingLen reports whether the in-memory ring has any lines. A ring that is
// only filtered by "since" is not empty; journald must not be used to fill it.
func logRingLen() int {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	return len(logRing)
}

// serverLogLinesSince returns at most n recent lines written at or after
// sinceUnix (0 = no lower bound). The desktop uses this after "clear" so a
// navigation-triggered reload cannot bring cleared lines back.
func serverLogLinesSince(n int, sinceUnix int64) []string {
	if n <= 0 {
		n = 200
	}
	logRingMu.Lock()
	defer logRingMu.Unlock()
	if len(logRing) == 0 {
		return nil
	}
	start := len(logRing) - n
	if start < 0 {
		start = 0
	}
	if sinceUnix > 0 {
		for start < len(logRing) {
			at := time.Time{}
			if start < len(logRingAt) {
				at = logRingAt[start]
			}
			if at.Unix() >= sinceUnix {
				break
			}
			start++
		}
	}
	if start >= len(logRing) {
		return nil
	}
	out := make([]string, len(logRing)-start)
	copy(out, logRing[start:])
	return out
}
