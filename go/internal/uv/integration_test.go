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
	ctx := context.Background()
	var ver, bin string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		ver = latestVersion(ctx, true)
		if ver != "" {
			bin, err = Provision(ctx, ver, true)
			if err == nil {
				break
			}
		} else {
			err = context.DeadlineExceeded
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "tools", "uv", ver, uvBinaryName()); bin != want {
		t.Fatalf("provisioned %q want %q", bin, want)
	}
	got, err := Version(ctx, bin)
	if err != nil || !AtLeast(got, MinVersion) {
		t.Fatalf("version %q err %v", got, err)
	}
}
