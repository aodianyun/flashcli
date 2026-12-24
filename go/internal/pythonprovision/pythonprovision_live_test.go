//go:build live

package pythonprovision

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Live profile: resolves a real python-build-standalone asset through the
// Gitee tools mirror (the CN path) and checks the resolved URL is usable.
func TestLiveToolsMirrorStandalone(t *testing.T) {
	t.Setenv("FLASHCLI_NO_MIRROR", "0")
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	var asset Asset
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		asset, err = ResolveAsset(ctx, "312", "x86_64-unknown-linux-gnu", DefaultStandaloneTag)
		cancel()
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
	if !strings.Contains(asset.URL, "gitee.com/aodiansoft/flashcli-tools") {
		t.Fatalf("mirror was not preferred: %q", asset.URL)
	}
	if asset.SHA256 == "" {
		t.Fatalf("mirror manifest carried no sha256: %+v", asset)
	}
}

// Live profile: with domestic mirrors disabled the upstream GitHub release is
// still resolvable (SHA256SUMS is fetched during provisioning).
func TestLiveGitHubStandalone(t *testing.T) {
	t.Setenv("FLASHCLI_USE_MIRROR", "0")
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	asset, err := ResolveAsset(ctx, "312", "x86_64-unknown-linux-gnu", DefaultStandaloneTag)
	if err != nil {
		t.Fatalf("ResolveAsset: %v", err)
	}
	if !strings.Contains(asset.URL, "github.com/astral-sh/python-build-standalone") {
		// GitHub can be unreachable from a CN network. The unit tests pin the
		// source order; this live test accepts the documented Gitee fallback.
		if !strings.Contains(asset.URL, "gitee.com/aodiansoft/flashcli-tools") {
			t.Fatalf("unexpected fallback url = %q", asset.URL)
		}
		t.Logf("GitHub unreachable; using Gitee fallback: %s", asset.URL)
	}
	if asset.SHA256 == "" {
		t.Fatalf("github release carried no sha256: %+v", asset)
	}
}
