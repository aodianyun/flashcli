//go:build !windows

package flashhub

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSweepDownloadTempsCannotFollowParentSymlinkSwapOutsideRoot(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	outside := t.TempDir()
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	insideTemp := filepath.Join(nested, ".flashhub-download-stale")
	outsideTemp := filepath.Join(outside, ".flashhub-download-stale")
	for _, path := range []string{insideTemp, outsideTemp} {
		if err := os.WriteFile(path, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-staleDownloadTempAge - time.Minute)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFS.Close()
	swapped := false
	err = sweepDownloadTemps(root, time.Now(), func(path string) error {
		if !swapped {
			moved := filepath.Join(root, "nested-moved")
			if err := os.Rename(nested, moved); err != nil {
				return err
			}
			if err := os.Symlink(outside, nested); err != nil {
				return err
			}
			swapped = true
		}
		return rootFS.Remove(filepath.FromSlash(path))
	})
	if err == nil {
		t.Fatal("sweep unexpectedly removed through the swapped parent symlink")
	}
	if _, err := os.Stat(outsideTemp); err != nil {
		t.Fatalf("outside temporary file was removed: %v", err)
	}
}

func TestSweepDownloadTempsSkipsSymlinkBundleRoot(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	temp := filepath.Join(outside, ".flashhub-download-stale")
	if err := os.WriteFile(temp, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-staleDownloadTempAge - time.Minute)
	if err := os.Chtimes(temp, old, old); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "bundle-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := sweepDownloadTemps(link, time.Now(), nil); err != nil {
		t.Fatalf("sweep symlink root: %v", err)
	}
	if _, err := os.Stat(temp); err != nil {
		t.Fatalf("file outside the selected Bundle root was removed: %v", err)
	}
}
