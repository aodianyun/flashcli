package architecture_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The CLI is a bundle dev/test tool. It must not depend on the server-only
// application, model-id, device, or serve-supervisor packages; reintroducing
// one would make the CLI a second model/app surface.
func TestCLIDoesNotImportServerOnlyServices(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	cliDir := filepath.Join(filepath.Dir(file), "..", "..", "internal", "cli")
	forbidden := map[string]string{
		"github.com/aodianyun/flashcli/go/internal/apps":      "app management is a flashserver/desktop surface",
		"github.com/aodianyun/flashcli/go/internal/modelref":  "model-id resolution is a flashserver service",
		"github.com/aodianyun/flashcli/go/internal/device":    "device identity belongs to flashserver",
		"github.com/aodianyun/flashcli/go/internal/modelrun":  "serve supervision belongs to flashserver",
		"github.com/aodianyun/flashcli/go/internal/serveopts": "serve option translation belongs to flashserver",
		"github.com/aodianyun/flashcli/go/internal/modelview": "the model-id view belongs to flashserver",
	}
	entries, err := os.ReadDir(cliDir)
	if err != nil {
		t.Fatalf("read %s: %v", cliDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		path := filepath.Join(cliDir, name)
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, imp := range parsed.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if reason, banned := forbidden[importPath]; banned {
				t.Errorf("%s imports %s; %s", path, importPath, reason)
			}
		}
	}
}
