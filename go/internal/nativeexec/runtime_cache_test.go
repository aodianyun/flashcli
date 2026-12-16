package nativeexec

import (
	"context"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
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

func TestNativeEnvPlaceholderResolved(t *testing.T) {
	root := fixtureRoot(t)
	entry := &manifest.EntrySpec{Kind: "native-exec", Native: map[string]any{
		"command": []any{"bin/exec_echo"},
		"env":     map[string]any{"FIXTURE_CACHE": "{cache_dir}/sub"},
	}}
	spec, err := SpecFromEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_CACHE_DIR", "/stale/cache")
	t.Setenv("FLASHCLI_CACHE_CAPACITY_BYTES", "1")
	ph := Placeholders{Checkpoint: "/tmp/ckpt", BundleRoot: root, Preset: "exec_echo", CacheDir: "/tmp/derived/demo"}
	p, err := Start(context.Background(), spec, ph, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close(context.Background())
	cmd := p.cmd
	found := false
	for _, kv := range cmd.Env {
		if kv == "FIXTURE_CACHE=/tmp/derived/demo/sub" {
			found = true
		}
		if strings.Contains(kv, "stale/cache") || strings.HasPrefix(kv, "FLASHCLI_CACHE_CAPACITY_BYTES=1") {
			t.Fatalf("stale inherited cache env leaked into child: %q", kv)
		}
	}
	if !found {
		t.Fatalf("resolved cache placeholder missing from native env")
	}
}
