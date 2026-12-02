//go:build flashrt

package nativeabi

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/nativeexec"
)

// FlashRT profile: compiles the abi_echo fixture against the real headers and
// checks the v1 prefix after dlopen.
func TestOpenABIEcho(t *testing.T) {
	cc := lookCC()
	if cc == "" {
		t.Fatal("flashrt profile requires cc/gcc")
	}
	dirs := strings.Split(envOr("FLASHRT_INCLUDE_DIRS", "/app/FlashRT/runtime/include:/app/FlashRT/exec/include"), ":")
	includeArgs := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d != "" {
			includeArgs = append(includeArgs, "-I"+d)
		}
	}
	header := filepath.Join(dirs[0], "flashrt", "model_runtime.h")
	if _, err := os.Stat(header); err != nil {
		t.Fatalf("flashrt profile requires FlashRT headers: %v", err)
	}

	src, err := filepath.Abs(filepath.Join("..", "..", "..", "tests", "contract", "conformance", "fixtures", "abi_echo", "src", "abi_echo.c"))
	if err != nil {
		t.Fatal(err)
	}
	so := filepath.Join(t.TempDir(), "libabi_echo.so")
	args := append([]string{"-shared", "-fPIC", "-o", so, src}, includeArgs...)
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}

	spec := Spec{
		Library:    so,
		OpenSymbol: DefaultOpenSymbol,
		Config:     map[string]any{"precision": "{option:precision}"},
	}
	ph := nativeexec.Placeholders{Options: map[string]string{"precision": "fp16"}}
	lib, err := Open(spec, ph)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer lib.Close()

	if lib.ABIVersion != 1 {
		t.Fatalf("abi_version = %d", lib.ABIVersion)
	}
	if lib.StructSize < uint32(V1BaseSize) {
		t.Fatalf("struct_size = %d < %d", lib.StructSize, V1BaseSize)
	}
	if lib.ConfigJSON() != `{"precision":"fp16"}` {
		t.Fatalf("config = %s", lib.ConfigJSON())
	}
}

func lookCC() string {
	for _, name := range []string{"cc", "gcc"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
