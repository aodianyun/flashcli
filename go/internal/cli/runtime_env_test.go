package cli

import (
	"slices"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func TestRuntimeInferEnvCanonicalCells(t *testing.T) {
	cuda := runtimeInferEnv(nil, "sm120-cu130-linux-x86_64-py312")
	if !slices.Equal(cuda, []string{
		"FLASHCLI_RUNTIME_ENV_KEY=sm120-cu130-linux-x86_64-py312",
		"FLASHCLI_RUNTIME_CUDA_TAG=130",
	}) {
		t.Fatalf("CUDA infer env = %v", cuda)
	}
	for _, key := range []string{
		"gfx1151-rocm102-linux-x86_64-py312",
		"xelpg-ze-windows-x86_64-py312",
		"cpu-windows-x86_64-py312",
	} {
		if got := runtimeInferEnv(nil, key); !slices.Equal(got, []string{"FLASHCLI_RUNTIME_ENV_KEY=" + key}) {
			t.Fatalf("non-CUDA infer env for %q = %v", key, got)
		}
	}
	if got := runtimeInferEnv(nil, "  "); len(got) != 0 {
		t.Fatalf("empty infer env = %v", got)
	}
}

func TestRuntimeInferEnvUsesSymbolicMatchMetadata(t *testing.T) {
	const key = "shared-nvidia-linux-x86_64"
	m := &manifest.Manifest{Environments: map[string]map[string]any{
		key: {"match": map[string]any{
			"vendor":     "nvidia",
			"cuda":       []any{"130"},
			"os":         "linux",
			"arch":       "x86_64",
			"python_abi": "312",
		}},
	}}
	got := runtimeInferEnv(m, key)
	want := []string{
		"FLASHCLI_RUNTIME_ENV_KEY=" + key,
		"FLASHCLI_RUNTIME_CUDA_TAG=130",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("symbolic CUDA infer env = %v, want %v", got, want)
	}
}
