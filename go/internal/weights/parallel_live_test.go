//go:build livebig

package weights

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Opt-in real-network check for the multi-connection downloader. It fetches
// the first FLASHCLI_LIVE_BIG_MIB (default 64) of a large HuggingFace file and
// reports throughput, so the single-stream throttle can be compared with the
// parallel path:
//
//	FLASHCLI_DOWNLOAD_CONNECTIONS=8 go test -tags=livebig -run TestLiveParallelSpeed -v ./internal/weights
func TestLiveParallelSpeed(t *testing.T) {
	url := envOr("FLASHCLI_LIVE_BIG_URL", "https://hf-mirror.com/openai-community/gpt2/resolve/main/model.safetensors")
	mib := envInt("FLASHCLI_LIVE_BIG_MIB", 64)
	size := int64(mib) << 20
	if size <= 0 {
		t.Fatalf("FLASHCLI_LIVE_BIG_MIB=%d", mib)
	}
	conns := envInt("FLASHCLI_DOWNLOAD_CONNECTIONS", 8)
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", strconv.Itoa(conns))
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	// This measures the built-in ranged downloader, not the optional accelerator.
	t.Setenv("FLASHCLI_DOWNLOAD_ACCELERATOR", "off")

	dest := filepath.Join(t.TempDir(), "prefix.bin")
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := downloadFileWithResume(ctx, url, dest, size, nil, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	elapsed := time.Since(start)
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < size {
		t.Fatalf("downloaded %d bytes, want at least %d", info.Size(), size)
	}
	speed := float64(info.Size()) / elapsed.Seconds() / (1 << 20)
	t.Logf("connections=%d bytes=%d elapsed=%s speed=%.2f MiB/s", conns, info.Size(), elapsed, speed)
}
