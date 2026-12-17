package nativeexec

import (
	"strings"
	"testing"
)

func TestPlaceholdersResolveCacheDir(t *testing.T) {
	p := Placeholders{CacheDir: "/cache/demo", CacheCapacityBytes: "4096"}
	if got := p.Resolve("--cache={cache_dir}/data --cap={cache_capacity_bytes}"); got != "--cache=/cache/demo/data --cap=4096" {
		t.Fatalf("resolve=%q", got)
	}
	env := strings.Join(p.ScriptEnv(), "\n")
	for _, want := range []string{"FLASHCLI_CACHE_DIR=/cache/demo", "FLASHCLI_CACHE_CAPACITY_BYTES=4096"} {
		if !strings.Contains(env, want) {
			t.Fatalf("ScriptEnv missing %q:\n%s", want, env)
		}
	}
	plain := strings.Join((Placeholders{}).ScriptEnv(), "\n")
	if strings.Contains(plain, "FLASHCLI_CACHE_DIR") || strings.Contains(plain, "FLASHCLI_CACHE_CAPACITY_BYTES") {
		t.Fatalf("ScriptEnv should omit empty cache env:\n%s", plain)
	}
}
