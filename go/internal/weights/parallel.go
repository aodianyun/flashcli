package weights

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

// Ranged, multi-connection downloads for large files.
//
// CDN mirrors throttle a single stream; aria2c-style clients reach much higher
// throughput with many range requests over separate HTTP/1.1 connections. Each
// chunk is written to its own part file (separate inodes avoid pwrite lock
// contention on one file) and merged at the end. Part files double as resume
// state: a complete part is never requested again.
//
// Small files and servers without Range support keep the sequential path.

var errRangeUnsupported = errors.New("weights: server does not support ranged downloads")

const (
	defaultDownloadConnections = 16
	maxDownloadConnections     = 64
	defaultParallelMinMiB      = 32
	defaultChunkMiB            = 4
	defaultStallSeconds        = 90
	downloadChunkAttempts      = 3
)

func downloadConnections() int {
	n := envInt("FLASHCLI_DOWNLOAD_CONNECTIONS", defaultDownloadConnections)
	if n < 1 {
		n = 1
	}
	if n > maxDownloadConnections {
		n = maxDownloadConnections
	}
	return n
}

func downloadChunkBytes() int64 {
	mib := envInt("FLASHCLI_DOWNLOAD_CHUNK_MIB", defaultChunkMiB)
	if mib < 1 {
		mib = 1
	}
	return int64(mib) << 20
}

func parallelMinBytes() int64 {
	mib := envInt("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", defaultParallelMinMiB)
	if mib < 1 {
		mib = 1
	}
	return int64(mib) << 20
}

func downloadStallTimeout() time.Duration {
	sec := envInt("FLASHCLI_DOWNLOAD_STALL_SECONDS", defaultStallSeconds)
	if sec < 0 {
		sec = 0
	}
	return time.Duration(sec) * time.Second
}

// stallWatch cancels a download when no bytes arrive for the configured time.
type stallWatch struct {
	last    atomic.Int64
	timeout time.Duration
}

func newStallWatch() *stallWatch {
	w := &stallWatch{timeout: downloadStallTimeout()}
	w.touch()
	return w
}

func (w *stallWatch) touch() { w.last.Store(time.Now().UnixNano()) }

func (w *stallWatch) run(ctx context.Context, cancel context.CancelFunc) {
	if w == nil || w.timeout <= 0 {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if w.expired() {
				cancel()
				return
			}
		}
	}
}

func (w *stallWatch) expired() bool {
	if w == nil || w.timeout <= 0 {
		return false
	}
	return time.Since(time.Unix(0, w.last.Load())) > w.timeout
}

func (w *stallWatch) error(url string) error {
	if w != nil && w.timeout > 0 {
		return fmt.Errorf("download %s stalled for %s with no data (check the network or retry)", shortURL(url), w.timeout)
	}
	return fmt.Errorf("download %s stalled (check the network or retry)", shortURL(url))
}

type downloadChunk struct {
	index      int
	start, end int64
}

// chunkPath includes the absolute start offset, not the plan index. A part
// written for a plan that began at 8 GiB must never be reused as chunk 0 of a
// plan that begins at 0; that silently corrupts the assembled file.
func chunkPath(destPath string, start int64) string {
	return destPath + ".incomplete.part" + strconv.FormatInt(start, 10)
}

func chunkPlan(size, chunk int64) []downloadChunk {
	return chunkPlanFrom(0, size, chunk)
}

// chunkPlanFrom plans the ranges still missing after start bytes. Indices stay
// dense so part files from an earlier attempt at the same start are reused.
func chunkPlanFrom(start, size, chunk int64) []downloadChunk {
	if start < 0 {
		start = 0
	}
	parts := make([]downloadChunk, 0, (size-start+chunk-1)/chunk)
	for from := start; from < size; from += chunk {
		end := from + chunk - 1
		if end >= size {
			end = size - 1
		}
		parts = append(parts, downloadChunk{index: len(parts), start: from, end: end})
	}
	return parts
}

// resolveDownloadURL follows redirects once and returns the final URL.
func resolveDownloadURL(ctx context.Context, url string, headers http.Header) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	for k, vs := range headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	setDownloadUserAgent(req)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String()
	}
	return ""
}

// downloadFileParallel fetches a file in ranges with a worker pool.
// Returns errRangeUnsupported when the server ignores Range.
func downloadFileParallel(
	ctx context.Context,
	url, destPath string,
	size, start int64,
	headers http.Header,
	onBytes func(int),
	watch *stallWatch,
) error {
	workers := downloadConnections()
	chunk := downloadChunkBytes()
	if workers < 2 || size < parallelMinBytes() || start >= size {
		return errRangeUnsupported
	}
	chunks := chunkPlanFrom(start, size, chunk)
	if len(chunks) < 2 {
		return errRangeUnsupported
	}
	cleanupOrphanChunks(destPath, chunks)
	// Resolve the redirect once. HF mirrors redirect to a signed CDN URL;
	// following that redirect for every chunk adds a round trip per chunk and
	// caps throughput. aria2c/m314dl resolve once and download all ranges from
	// the final URL.
	if final := resolveDownloadURL(ctx, url, headers); final != "" {
		url = final
	}

	done := make(map[int]bool, len(chunks))
	pending := make([]downloadChunk, 0, len(chunks))
	for _, part := range chunks {
		expected := part.end - part.start + 1
		if st, err := os.Stat(chunkPath(destPath, part.start)); err == nil && st.Size() == expected {
			done[part.index] = true
			if onBytes != nil {
				onBytes(int(expected))
			}
			continue
		}
		pending = append(pending, part)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watch.run(runCtx, cancel)

	jobs := make(chan downloadChunk)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		rangeErr atomic.Bool
	)
	fail := func(err error) {
		if errors.Is(err, errRangeUnsupported) {
			rangeErr.Store(true)
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
		cancel()
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for part := range jobs {
				if runCtx.Err() != nil {
					return
				}
				if err := downloadChunkFile(runCtx, url, destPath, part, headers, watch, onBytes); err != nil {
					fail(err)
					return
				}
				mu.Lock()
				done[part.index] = true
				mu.Unlock()
			}
		}()
	}
	for _, part := range pending {
		select {
		case jobs <- part:
		case <-runCtx.Done():
			break
		}
		if runCtx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()

	if rangeErr.Load() {
		removeChunkFiles(destPath, chunks)
		return errRangeUnsupported
	}
	if firstErr != nil {
		if watch.expired() {
			return watch.error(url)
		}
		return firstErr
	}
	if len(done) != len(chunks) {
		return fmt.Errorf("download %s: %d/%d chunks complete", url, len(done), len(chunks))
	}
	// Merging copies every part into one file. Report it: without a phase
	// change the UI sits at 99% with no feedback while a multi-GB file is
	// assembled.
	progress.NoteCtx(ctx, "assembling %s from %d parts ...", filepath.Base(destPath), len(chunks))
	return mergeChunks(destPath, chunks, start > 0)
}

func downloadChunkFile(
	ctx context.Context,
	url, destPath string,
	part downloadChunk,
	headers http.Header,
	watch *stallWatch,
	onBytes func(int),
) error {
	var last error
	for attempt := 0; attempt < downloadChunkAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := fetchChunk(ctx, url, chunkPath(destPath, part.start), part, headers, watch, onBytes)
		if err == nil {
			return nil
		}
		last = err
		if errors.Is(err, errRangeUnsupported) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelay(attempt)):
		}
	}
	return last
}

func fetchChunk(
	ctx context.Context,
	url, path string,
	part downloadChunk,
	headers http.Header,
	watch *stallWatch,
	onBytes func(int),
) error {
	expected := part.end - part.start + 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for k, vs := range headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	setDownloadUserAgent(req)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", part.start, part.end))
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return errs.Wrap("download "+shortURL(url), err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		return errRangeUnsupported
	default:
		return httpStatusError(url, resp.StatusCode)
	}

	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return errs.Wrap("write "+path, err)
	}
	buf := make([]byte, 1<<20)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			watch.touch()
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return errs.Wrap("write "+path, werr)
			}
			written += int64(n)
			if onBytes != nil {
				onBytes(n)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return errs.Wrap("read "+shortURL(url), rerr)
		}
	}
	if err := out.Close(); err != nil {
		return errs.Wrap("write "+path, err)
	}
	if written != expected {
		return fmt.Errorf("download %s range %d-%d: got %d bytes, want %d (retry resumes the range)", shortURL(url), part.start, part.end, written, expected)
	}
	return nil
}

// mergeChunks appends the completed ranges to the output file. With a prefix
// (resumed contiguous download) the existing bytes are kept and parts follow.
func mergeChunks(destPath string, chunks []downloadChunk, prefix bool) error {
	tmp := destPath + ".incomplete"
	flags := os.O_CREATE | os.O_WRONLY
	if prefix {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(tmp, flags, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for _, part := range chunks {
		in, err := os.Open(chunkPath(destPath, part.start))
		if err != nil {
			out.Close()
			return err
		}
		_, cerr := io.CopyBuffer(out, in, buf)
		in.Close()
		if cerr != nil {
			out.Close()
			return cerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, destPath); err != nil {
		return err
	}
	for _, part := range chunks {
		_ = os.Remove(chunkPath(destPath, part.start))
	}
	return nil
}

// cleanupOrphanChunks removes part files from a different plan (for example an
// older run that resumed a contiguous prefix at another offset).
func cleanupOrphanChunks(destPath string, chunks []downloadChunk) {
	planned := make(map[string]bool, len(chunks))
	for _, part := range chunks {
		planned[chunkPath(destPath, part.start)] = true
	}
	matches, _ := filepath.Glob(destPath + ".incomplete.part*")
	for _, path := range matches {
		if !planned[path] {
			_ = os.Remove(path)
		}
	}
}

func removeChunkFiles(destPath string, chunks []downloadChunk) {
	// Keep .incomplete: with a resumed download it holds the already committed
	// prefix the sequential fallback continues from.
	for _, part := range chunks {
		_ = os.Remove(chunkPath(destPath, part.start))
	}
}

func isDownloadPartFile(name string) bool {
	return strings.Contains(name, ".incomplete.part")
}
