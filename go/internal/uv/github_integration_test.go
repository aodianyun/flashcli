//go:build github

package uv

import (
	"context"
	"path/filepath"
	"testing"
)

// GitHub profile: provisions uv from the GitHub release fallback.
func TestProvisionGitHubIntegration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	bin, err := provisionGitHub(context.Background(), DefaultVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "tools", "uv", DefaultVersion, "uv"); bin != want {
		t.Fatalf("provisioned %q want %q", bin, want)
	}
	if got, err := Version(context.Background(), bin); err != nil || !AtLeast(got, MinVersion) {
		t.Fatalf("version %q err %v", got, err)
	}
}
