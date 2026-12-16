package nativeabi

import (
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/nativeexec"
)

func TestResolveConfigExpandsCacheDir(t *testing.T) {
	got, err := resolveConfig(map[string]any{
		"cache":  "{cache_dir}",
		"nested": map[string]any{"dir": "{cache_dir}/sub"},
	}, nativeexec.Placeholders{CacheDir: "/tmp/derived/demo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"cache":"/tmp/derived/demo"`, `"dir":"/tmp/derived/demo/sub"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("config=%s missing %s", got, want)
		}
	}
}
