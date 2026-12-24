//go:build live

package uv

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Live profile: provisions uv from the PyPI mirror.
func TestProvisionIntegration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("PIP_INDEX_URL", "https://mirrors.aliyun.com/pypi/simple/")
	t.Setenv("FLASHCLI_UV_VERSION", "")
	var ver, bin string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		ver = latestVersion(ctx, true)
		if ver != "" {
			bin, err = Provision(ctx, ver, true)
			if err == nil {
				cancel()
				break
			}
		} else {
			err = context.DeadlineExceeded
		}
		cancel()
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if want := filepath.Join(home, "tools", "uv", ver, uvBinaryName()); bin != want {
		t.Fatalf("provisioned %q want %q", bin, want)
	}
	got, err := Version(ctx, bin)
	if err != nil || !AtLeast(got, MinVersion) {
		t.Fatalf("version %q err %v", got, err)
	}
}
