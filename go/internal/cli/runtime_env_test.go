package cli

import (
	"slices"
	"testing"
)

func TestRuntimeInferEnvCanonicalCells(t *testing.T) {
	cuda := runtimeInferEnv("sm120-cu130-linux-x86_64-py312")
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
		if got := runtimeInferEnv(key); !slices.Equal(got, []string{"FLASHCLI_RUNTIME_ENV_KEY=" + key}) {
			t.Fatalf("non-CUDA infer env for %q = %v", key, got)
		}
	}
	if got := runtimeInferEnv("  "); len(got) != 0 {
		t.Fatalf("empty infer env = %v", got)
	}
}
