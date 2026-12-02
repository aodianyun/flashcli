//go:build live

package pythonprovision

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Live profile: resolves a real FlashHub standalone asset (no tarball download).
func TestLiveFlashHubStandalone(t *testing.T) {
	var asset Asset
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		asset, err = ResolveAsset(context.Background(), "312", "x86_64-unknown-linux-gnu", DefaultStandaloneTag, standaloneRepoURL())
		if err == nil {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	if err != nil {
		t.Fatalf("ResolveAsset: %v", err)
	}
	if !strings.Contains(asset.Filename, "cpython-3.12") {
		t.Fatalf("filename = %q", asset.Filename)
	}
	if asset.URL == "" {
		t.Fatalf("empty url")
	}
}
