package inferexec

import (
	"strings"
	"testing"
)

func TestBuildEnvStripsStaleRuntimeCacheEnv(t *testing.T) {
	env := BuildEnv([]string{
		"FLASHCLI_CACHE_DIR=/stale",
		"FLASHCLI_CACHE_CAPACITY_BYTES=1",
		"KEEP=1",
	}, "rt", "/bundle", "/venv")
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "FLASHCLI_CACHE_DIR=") || strings.Contains(joined, "FLASHCLI_CACHE_CAPACITY_BYTES=") {
		t.Fatalf("stale cache env must be stripped:\n%s", joined)
	}
	if !strings.Contains(joined, "KEEP=1") {
		t.Fatalf("unrelated env lost:\n%s", joined)
	}
}
