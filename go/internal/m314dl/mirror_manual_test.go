//go:build mirrorcheck

package m314dl

import (
	"context"
	"testing"
	"time"
)

// Opt-in check that the real mirrored release provisions end to end:
//
//	python3 -m http.server 8099 --directory dist/tools/m314dl/0.3.19 &
//	FLASHCLI_M314DL_BASE=http://127.0.0.1:8099 FLASHCLI_HOME=$(mktemp -d) \
//	  go test -tags=mirrorcheck -run TestProvisionFromEnvMirror -v ./internal/m314dl
func TestProvisionFromEnvMirror(t *testing.T) {
	// With FLASHCLI_M314DL_BASE unset the default chain runs: the Gitee mirror
	// first, then the upstream GitHub release.
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	bin, err := Provision(ctx, DefaultVersion, false)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Version(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("provisioned %s (%s)", bin, v)
}
