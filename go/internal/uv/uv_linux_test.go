//go:build linux

package uv

import (
	"runtime"
	"testing"
)

func TestGithubArch(t *testing.T) {
	got, err := githubArch()
	if err != nil {
		t.Fatal(err)
	}
	switch runtime.GOARCH {
	case "amd64":
		if got != "x86_64" {
			t.Fatalf("got %q", got)
		}
	case "arm64":
		if got != "aarch64" {
			t.Fatalf("got %q", got)
		}
	}
}
