package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelsShowPrintsAlternates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	bundle := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"weights": map[string]any{
				"source": "huggingface", "repo": "org/model",
				"revision": "1111111111111111111111111111111111111111",
				"alternates": map[string]any{
					"source": "modelscope", "repo": "ms/model",
					"revision": "3333333333333333333333333333333333333333",
				},
			},
		},
		"environments": map[string]any{
			"linux": map[string]any{"runtime": "runtime/linux"},
		},
	}
	blob, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(bundle, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	out := cliOutput(t, "models", "show", bundle)
	for _, want := range []string{"source: huggingface", "repo: org/model", "alternates:", "repo: ms/model"} {
		if !strings.Contains(out, want) {
			t.Fatalf("models show missing %q:\n%s", want, out)
		}
	}
}
