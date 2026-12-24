//go:build liveaccel

package weights

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Opt-in real-network check for the m314dl accelerator. It downloads the
// OpenAI GPT-2 safetensors file (548 MiB) through downloadFileWithResume and
// fails if the accelerator was not attempted.
//
//	FLASHCLI_M314DL_BIN=/path/to/m314dl go test -tags=liveaccel -run TestLiveAcceleratorSpeed -v ./internal/weights
func TestLiveAcceleratorSpeed(t *testing.T) {
	url := os.Getenv("FLASHCLI_LIVE_ACCEL_URL")
	if url == "" {
		url = "https://hf-mirror.com/openai-community/gpt2/resolve/main/model.safetensors"
	}
	size := int64(548105171)
	dest := filepath.Join(t.TempDir(), "model.safetensors")

	old := startAccelerator
	used := false
	startAccelerator = func(ctx context.Context) (accelerator, error) {
		used = true
		return old(ctx)
	}
	defer func() { startAccelerator = old }()

	var got atomic.Int64
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := downloadFileWithResume(ctx, url, dest, size, nil, func(n int) {
		got.Add(int64(n))
	}); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != size {
		t.Fatalf("size = %d, want %d", info.Size(), size)
	}
	spd := float64(got.Load()) / (1 << 20) / elapsed.Seconds()
	t.Logf("accelerator=%v bytes=%d elapsed=%s speed=%.1f MiB/s", used, got.Load(), elapsed, spd)
	if !used {
		t.Fatal("accelerator was not attempted")
	}
}
