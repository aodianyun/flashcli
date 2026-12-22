package setup

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestRunDiagDecodesChildOutput(t *testing.T) {
	var buf bytes.Buffer
	oldDiag := diag
	SetLog(&buf)
	t.Cleanup(func() { diag = oldDiag })

	calls := 0
	i := installer{
		env: Env{OS: "linux", Arch: "amd64"},
		out: io.Discard,
		runner: func(context.Context, string, ...string) ([]byte, error) {
			calls++
			if calls == 1 {
				return []byte("a\x00b\x00"), nil
			}
			return []byte("plain"), nil
		},
	}
	if err := i.runDiag(context.Background(), "fake-child"); err != nil {
		t.Fatalf("runDiag: %v", err)
	}
	if got := buf.String(); got != "ab" {
		t.Fatalf("diag = %q", got)
	}
	if err := i.runDiag(context.Background(), "fake-child"); err != nil {
		t.Fatalf("runDiag: %v", err)
	}
	if got := buf.String(); got != "abplain" {
		t.Fatalf("diag after plain output = %q", got)
	}
}
