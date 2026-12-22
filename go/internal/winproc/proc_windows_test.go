//go:build windows

package winproc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchesExecutableCurrentProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ok, err := MatchesExecutable(os.Getpid(), exe)
	if err != nil || !ok {
		t.Fatalf("MatchesExecutable(current, %q) = %v, %v", exe, ok, err)
	}
}

func TestMatchesExecutableRejectsUnexpectedImage(t *testing.T) {
	ok, err := MatchesExecutable(os.Getpid(), filepath.Join(t.TempDir(), "flashserver.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("current test process must not match an unrelated flashserver.exe path")
	}
}
