package weights

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type rangeTestServer struct {
	data        []byte
	ignoreRange bool
	slow        bool

	mu            sync.Mutex
	ranges        []string
	concurrent    int
	maxConcurrent int
}

func (s *rangeTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.concurrent++
	if s.concurrent > s.maxConcurrent {
		s.maxConcurrent = s.concurrent
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.concurrent--
		s.mu.Unlock()
	}()

	rng := r.Header.Get("Range")
	s.mu.Lock()
	s.ranges = append(s.ranges, rng)
	s.mu.Unlock()

	if s.slow {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(s.data[:1])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
			return
		}
	}

	if s.ignoreRange || rng == "" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(s.data)
		return
	}
	start, end, err := parseTestRange(rng, int64(len(s.data)))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(s.data)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(s.data[start : end+1])
}

func parseTestRange(header string, size int64) (int64, int64, error) {
	if !strings.HasPrefix(header, "bytes=") {
		return 0, 0, fmt.Errorf("bad range %q", header)
	}
	parts := strings.Split(strings.TrimPrefix(header, "bytes="), "-")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("bad range %q", header)
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return 0, 0, err
		}
	}
	if start < 0 || end >= size || start > end {
		return 0, 0, fmt.Errorf("range out of bounds %q", header)
	}
	return start, end, nil
}

func TestDownloadFileParallelUsesMultipleRanges(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "4")
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_CHUNK_MIB", "1")
	data := bytes.Repeat([]byte("abcdefgh"), 512*1024) // 4 MiB
	srv := &rangeTestServer{data: data}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "model.safetensors")
	var total atomic.Int64
	if err := downloadFileWithResume(context.Background(), ts.URL, dest, int64(len(data)), nil, func(n int) {
		total.Add(int64(n))
	}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(data))
	}
	if total.Load() != int64(len(data)) {
		t.Fatalf("progress bytes = %d, want %d", total.Load(), len(data))
	}
	srv.mu.Lock()
	ranges := append([]string(nil), srv.ranges...)
	maxConcurrent := srv.maxConcurrent
	srv.mu.Unlock()
	if len(ranges) < 4 {
		t.Fatalf("ranges = %d (%v), want at least 4 one-MiB chunks", len(ranges), ranges)
	}
	if maxConcurrent < 2 {
		t.Fatalf("max concurrency = %d, want >= 2", maxConcurrent)
	}
	parts, _ := filepath.Glob(dest + ".incomplete.part*")
	if len(parts) != 0 {
		t.Fatalf("part files left behind: %v", parts)
	}
}

func TestDownloadFileFallbackWhenRangeIsIgnored(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "4")
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_CHUNK_MIB", "1")
	data := bytes.Repeat([]byte("0123456789"), 200*1024) // ~2 MiB
	srv := &rangeTestServer{data: data, ignoreRange: true}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "model.bin")
	if err := downloadFileWithResume(context.Background(), ts.URL, dest, int64(len(data)), nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("fallback download mismatch: %d bytes", len(got))
	}
	parts, _ := filepath.Glob(dest + ".incomplete.part*")
	if len(parts) != 0 {
		t.Fatalf("part files left behind: %v", parts)
	}
}

func TestDownloadFileParallelResumesCompletedChunk(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "4")
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_CHUNK_MIB", "1")
	data := bytes.Repeat([]byte("resume!!"), 512*1024) // 4 MiB
	srv := &rangeTestServer{data: data}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "model.bin")
	if err := os.WriteFile(chunkPath(dest, 0), data[:1<<20], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := downloadFileWithResume(context.Background(), ts.URL, dest, int64(len(data)), nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("resumed download mismatch: %d bytes", len(got))
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, rng := range srv.ranges {
		if rng == "bytes=0-1048575" {
			t.Fatalf("completed chunk was requested again: %q", rng)
		}
	}
}

func TestDownloadFileParallelResumesContiguousPrefix(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "4")
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_CHUNK_MIB", "1")
	data := bytes.Repeat([]byte("prefix!!"), 512*1024) // 4 MiB
	srv := &rangeTestServer{data: data}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "model.bin")
	if err := os.WriteFile(dest+".incomplete", data[:1<<20], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := downloadFileWithResume(context.Background(), ts.URL, dest, int64(len(data)), nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("resumed download mismatch: %d bytes", len(got))
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.ranges) < 3 {
		t.Fatalf("ranges = %v, want at least 3 tail ranges", srv.ranges)
	}
	for _, rng := range srv.ranges {
		if rng == "bytes=0-1048575" {
			t.Fatalf("prefix was downloaded again: %q", rng)
		}
	}
}

func TestDownloadFileStallFails(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "1") // sequential path
	t.Setenv("FLASHCLI_DOWNLOAD_STALL_SECONDS", "1")
	data := bytes.Repeat([]byte("x"), 1024)
	srv := &rangeTestServer{data: data, slow: true}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dest := filepath.Join(t.TempDir(), "slow.bin")
	err := downloadFileWithResume(ctx, ts.URL, dest, int64(len(data)), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Fatalf("error = %v, want stall timeout", err)
	}
}
