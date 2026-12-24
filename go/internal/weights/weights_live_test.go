//go:build live

package weights

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func liveDownload(t *testing.T, spec Spec, dest string) error {
	t.Helper()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		err = Download(ctx, spec, dest, true, true)
		cancel()
		if err == nil {
			return nil
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 2 * time.Second)
		<-timer.C
	}
	return err
}

// Live profile: exercises the real HuggingFace mirror API.
func TestLiveHuggingFaceMirror(t *testing.T) {
	endpoint := envOr("FLASHCLI_LIVE_HF_ENDPOINT", "https://hf-mirror.com")
	dest := t.TempDir()
	spec := Spec{
		Source:        "huggingface",
		Repo:          "hf-internal-testing/tiny-random-gpt2",
		Revision:      "main",
		Endpoint:      endpoint,
		AllowPatterns: []string{"config.json"},
		Raw:           map[string]any{},
	}
	if err := liveDownload(t, spec, dest); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "config.json")); err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
}

// Live profile: exercises the real ModelScope API.
func TestLiveModelScope(t *testing.T) {
	endpoint := envOr("FLASHCLI_LIVE_MS_ENDPOINT", "https://www.modelscope.cn")
	dest := t.TempDir()
	spec := Spec{
		Source:        "modelscope",
		Repo:          "lerobot/pi05_libero_finetuned_v044",
		Revision:      "main",
		Endpoint:      endpoint,
		AllowPatterns: []string{"config.json"},
		Raw:           map[string]any{},
	}
	if err := liveDownload(t, spec, dest); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "config.json")); err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
}
