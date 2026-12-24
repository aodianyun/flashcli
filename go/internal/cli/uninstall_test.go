package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestUninstallAndPurgeExposeYesFlags(t *testing.T) {
	for _, command := range []string{"uninstall", "purge"} {
		root := New()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs([]string{command, "--help"})
		if err := root.Execute(); err != nil {
			t.Fatalf("%s --help: %v", command, err)
		}
		if !strings.Contains(out.String(), "-y, --yes") || !strings.Contains(out.String(), "Skip the Y/N confirmation") {
			t.Fatalf("%s help lacks -y/--yes:\n%s", command, out.String())
		}
	}
}

func TestConfirmUninstallRequiresExplicitY(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    bool
		wantErr bool
	}{
		{name: "lowercase y", input: "y\n", want: true},
		{name: "uppercase Y", input: "Y\n", want: true},
		{name: "yes word is not y", input: "yes\n", want: false},
		{name: "no", input: "n\n", want: false},
		{name: "empty line", input: "\n", want: false},
		{name: "EOF without input", input: "", want: false, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := New()
			cmd.SetIn(strings.NewReader(tc.input))
			var out bytes.Buffer
			cmd.SetOut(&out)
			got, err := confirmUninstall(cmd, "Delete test target?")
			if tc.wantErr {
				if !errors.Is(err, ErrFailed) {
					t.Fatalf("error = %v, want ErrFailed", err)
				}
				if !strings.Contains(out.String(), "confirmation required; use --yes") {
					t.Fatalf("missing --yes hint: %q", out.String())
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("confirmed = %v, want %v", got, tc.want)
			}
			if !tc.want && !strings.Contains(out.String(), "Aborted") {
				t.Fatalf("missing Aborted message: %q", out.String())
			}
		})
	}
}

func TestUninstallWithoutYesDoesNotDeleteOnNoInput(t *testing.T) {
	root := New()
	root.SetIn(strings.NewReader(""))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"uninstall"})
	err := root.Execute()
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("EOF error = %v, want ErrFailed", err)
	}
	if strings.Contains(out.String(), "uninstalled flashcli program") || !strings.Contains(out.String(), "Aborted") {
		t.Fatalf("EOF must abort before uninstalling:\n%s", out.String())
	}
}

func TestUninstallWithoutYesAbortsOnNo(t *testing.T) {
	root := New()
	root.SetIn(strings.NewReader("n\n"))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"uninstall"})
	if err := root.Execute(); err != nil {
		t.Fatalf("explicit no should abort without error: %v", err)
	}
	if strings.Contains(out.String(), "uninstalled flashcli program") || !strings.Contains(out.String(), "Aborted") {
		t.Fatalf("no must abort before uninstalling:\n%s", out.String())
	}
}
