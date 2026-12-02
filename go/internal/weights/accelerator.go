package weights

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/m314dl"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

// Optional download accelerator.
//
// The built-in ranged downloader is self-contained and always works, but some
// CDNs reward the adaptive scheduling of m314dl (4 MiB ranges, 4-64 connections,
// rate-limit backoff) with 2-3x the throughput. When m314dl can be resolved or
// provisioned it downloads each large file through its local RPC API; any
// failure falls back to the built-in downloader for that file.
//
// m314dl writes a contiguous output file plus `<out>.m314dl-state` (resume) and
// `<out>.m314dl/` (part files). We point it at our usual `.incomplete` path, so
// a cancelled run resumes with m314dl and a failed run resumes with the
// built-in downloader.

const (
	// acceleratorMinMiB is the smallest file worth a separate downloader
	// process. m314dl treats bodies up to 32 MiB as possible manifests, so
	// staying above that also guarantees file mode.
	defaultAcceleratorMinMiB = 33
	acceleratorPollInterval  = 500 * time.Millisecond
)

var errAcceleratorUnavailable = errors.New("weights: download accelerator unavailable")

// accelerator is the subset of m314dl.Client used here (fake in tests).
type accelerator interface {
	Add(ctx context.Context, url string, args []string) (int64, error)
	Jobs(ctx context.Context) ([]m314dl.Job, error)
	Job(ctx context.Context, id int64) (m314dl.Job, error)
	Stop(ctx context.Context, id int64) error
	Close()
}

// startAccelerator is replaceable in tests.
var startAccelerator = func(ctx context.Context) (accelerator, error) {
	bin, err := ensureAccelerator(ctx)
	if err != nil {
		return nil, err
	}
	return m314dl.Start(ctx, bin)
}

// Resolution (including provisioning) is attempted once per process: a model
// with many shards must not re-try unreachable mirrors for every file.
var (
	ensureOnce sync.Once
	ensureBin  string
	ensureErr  error
)

func ensureAccelerator(ctx context.Context) (string, error) {
	ensureOnce.Do(func() {
		ensureBin, ensureErr = m314dl.Ensure(ctx, progress.IsQuiet(), true)
		if ensureErr != nil {
			ensureErr = fmt.Errorf("%w: %v", errAcceleratorUnavailable, ensureErr)
		}
	})
	return ensureBin, ensureErr
}

func acceleratorEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FLASHCLI_DOWNLOAD_ACCELERATOR"))) {
	case "off", "none", "native", "0", "false", "no":
		return false
	}
	return true
}

func acceleratorMinBytes() int64 {
	mib := envInt("FLASHCLI_DOWNLOAD_ACCEL_MIN_MIB", defaultAcceleratorMinMiB)
	if mib < 1 {
		mib = 1
	}
	return int64(mib) << 20
}

// acceleratorEligible reports whether this file can use m314dl. Ranged part
// files from the built-in downloader must not be mixed with m314dl's state, so
// only a fresh file (or one with m314dl's own resume state) qualifies.
func acceleratorEligible(destPath string, start, size int64) bool {
	if !acceleratorEnabled() || size <= 0 || size < acceleratorMinBytes() {
		return false
	}
	if _, err := os.Stat(chunkPath(destPath, 0)); err == nil {
		return false
	}
	if start > 0 {
		if _, err := os.Stat(acceleratorStatePath(destPath)); err != nil {
			return false
		}
	}
	return true
}

func acceleratorTmpPath(destPath string) string { return destPath + ".incomplete" }
func acceleratorStatePath(destPath string) string {
	return acceleratorTmpPath(destPath) + ".m314dl-state"
}
func acceleratorTempDir(destPath string) string { return acceleratorTmpPath(destPath) + ".m314dl" }

var acceleratorPctRe = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)%`)

// acceleratorBytes maps a progress line (" 42.1% | 1/131 segs | ...") to the
// number of bytes it represents for a file of size bytes.
func acceleratorBytes(line string, size int64) int64 {
	m := acceleratorPctRe.FindStringSubmatch(line)
	if m == nil || size <= 0 {
		return 0
	}
	pct, err := strconv.ParseFloat(m[1], 64)
	if err != nil || pct < 0 {
		return 0
	}
	if pct > 100 {
		pct = 100
	}
	return int64(pct * float64(size) / 100)
}

// downloadWithM314DL downloads one file through m314dl's RPC API. It returns
// the number of bytes already reported through onBytes so the caller can avoid
// double-counting when it falls back to the built-in downloader.
func downloadWithM314DL(
	ctx context.Context,
	url, destPath string,
	size int64,
	headers http.Header,
	onBytes func(int),
) (reported int64, err error) {
	acc, err := startAccelerator(ctx)
	if err != nil {
		return 0, err
	}
	defer acc.Close()

	args := []string{
		"-o", acceleratorTmpPath(destPath),
		"-progress-interval", acceleratorPollInterval.String(),
	}
	if n := envInt("FLASHCLI_DOWNLOAD_CONNECTIONS", 0); n > 0 {
		args = append(args, "-t", strconv.Itoa(n))
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range headers[k] {
			args = append(args, "-H", k+": "+v)
		}
	}

	id, err := acc.Add(ctx, url, args)
	if err != nil {
		return 0, err
	}
	stop := func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = acc.Stop(sctx, id)
	}

	ticker := time.NewTicker(acceleratorPollInterval)
	defer ticker.Stop()
	lastChange := time.Now()
	lastSize := int64(-1)
	stall := downloadStallTimeout()

	for {
		select {
		case <-ctx.Done():
			stop()
			// Keep the m314dl state so the next run resumes where it stopped.
			return reported, ctx.Err()
		case <-ticker.C:
			jobs, jerr := acc.Jobs(ctx)
			if jerr != nil {
				if ctx.Err() != nil {
					stop()
					return reported, ctx.Err()
				}
				// The RPC server is local; a transient error is retried, but a
				// persistent one should not hang the download.
				if time.Since(lastChange) > stall {
					stop()
					return reported, fmt.Errorf("m314dl: cannot query job %d: %w", id, jerr)
				}
				continue
			}
			job, ok := findJob(jobs, id)
			if !ok {
				return reported, fmt.Errorf("m314dl: job %d disappeared", id)
			}
			// m314dl commits ranges in order, so the output file keeps growing
			// after the progress line reaches 100%. Count that as activity.
			if info, serr := os.Stat(acceleratorTmpPath(destPath)); serr == nil && info.Size() > lastSize {
				lastSize = info.Size()
				lastChange = time.Now()
			}
			if bytes := acceleratorBytes(job.Progress, size); bytes > reported {
				if onBytes != nil {
					onBytes(int(bytes - reported))
				}
				reported = bytes
				lastChange = time.Now()
			}
			switch job.State {
			case "done":
				if err := finalizeAccelerated(destPath, size); err != nil {
					return reported, err
				}
				if reported < size {
					if onBytes != nil {
						onBytes(int(size - reported))
					}
					reported = size
				}
				return reported, nil
			case "error":
				msg := strings.TrimSpace(job.Error)
				if msg == "" {
					msg = "job failed"
				}
				if detail, derr := acc.Job(ctx, id); derr == nil {
					if tail := lastLogLines(detail.Log, 4); tail != "" {
						msg += ": " + tail
					}
				}
				return reported, fmt.Errorf("m314dl: %s", msg)
			case "running":
				if stall > 0 && time.Since(lastChange) > stall {
					stop()
					return reported, fmt.Errorf("m314dl: download stalled for %s", stall)
				}
			}
		}
	}
}

func findJob(jobs []m314dl.Job, id int64) (m314dl.Job, bool) {
	for _, j := range jobs {
		if j.ID == id {
			return j, true
		}
	}
	return m314dl.Job{}, false
}

func lastLogLines(log string, n int) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// finalizeAccelerated verifies the completed file, drops m314dl's sidecars,
// and renames it into place.
func finalizeAccelerated(destPath string, size int64) error {
	tmp := acceleratorTmpPath(destPath)
	info, err := os.Stat(tmp)
	if err != nil {
		return fmt.Errorf("m314dl: output missing: %w", err)
	}
	if size > 0 && info.Size() != size {
		return fmt.Errorf("m314dl: output is %d bytes, want %d", info.Size(), size)
	}
	_ = os.Remove(acceleratorStatePath(destPath))
	_ = os.Remove(acceleratorStatePath(destPath) + ".tmp")
	_ = os.RemoveAll(acceleratorTempDir(destPath))
	if err := os.Rename(tmp, destPath); err != nil {
		return err
	}
	return nil
}

// clearAcceleratorState removes m314dl's resume state so the built-in
// downloader can safely append to the contiguous .incomplete file.
func clearAcceleratorState(destPath string) {
	_ = os.Remove(acceleratorStatePath(destPath))
	_ = os.Remove(acceleratorStatePath(destPath) + ".tmp")
	_ = os.RemoveAll(acceleratorTempDir(destPath))
}
