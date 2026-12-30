package apps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	// Keep persistent device identity initialization inside the test session,
	// never in the developer/CI user's real state directory.
	if tmp, err := os.MkdirTemp("", "flashcli-apps-test-"); err == nil {
		_ = os.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
		_ = os.Setenv("FLASHCLI_HOME", filepath.Join(tmp, "home"))
		code := m.Run()
		_ = os.RemoveAll(tmp)
		os.Exit(code)
	}
	os.Exit(m.Run())
}
