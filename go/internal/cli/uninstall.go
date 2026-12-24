package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aodianyun/flashcli/go/internal/installmeta"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/selfupdate"
)

func uninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall the standalone flashcli program, keeping model data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUninstall(cmd.OutOrStdout(), false)
		},
	}
}

func purgeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "purge",
		Short: "Uninstall the standalone flashcli program and remove all its data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUninstall(cmd.OutOrStdout(), true)
		},
	}
}

func runUninstall(out interface{ Write([]byte) (int, error) }, purge bool) error {
	exe, err := selfupdate.Executable()
	if err != nil {
		return fmt.Errorf("resolve running flashcli: %w", err)
	}
	marker, markerErr := installmeta.Load(installmeta.Path(exe))
	legacy := false
	if markerErr != nil {
		if !errors.Is(markerErr, os.ErrNotExist) {
			return fmt.Errorf("invalid install marker %s: %w (reinstall with the installer before removing)", installmeta.Path(exe), markerErr)
		}
		legacy = true
	}
	root, home := "", ""
	if legacy {
		home = paths.Home()
		fmt.Fprintf(out, "treating unmarked %s as a legacy standalone install\n", paths.Display(exe))
	} else {
		root = marker.InstallRoot
		home = marker.HomeDir
		if strings.TrimSpace(home) == "" {
			home = paths.Home()
		}
		if purge {
			if err := validateStandalonePurgePaths(root, home); err != nil {
				return err
			}
		}
	}
	if legacy && purge {
		return errors.New("purge requires an installer-managed standalone installation marker; run uninstall for an unmarked legacy binary")
	}
	// Remove only the standalone CLI's own PATH link/entry. Installer-managed
	// flashserver directories never contain this marker.
	if !legacy {
		if err := removeStandalonePath(root, exe); err != nil {
			fmt.Fprintf(out, "warn: remove PATH entry: %v\n", err)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), "flashcli_bundle-*.whl"))
	for _, wheel := range matches {
		if err := os.Remove(wheel); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(out, "warn: remove %s: %v\n", paths.Display(wheel), err)
		}
	}
	if !legacy {
		if err := os.Remove(installmeta.Path(exe)); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(out, "warn: remove install marker: %v\n", err)
		}
	}
	if err := removeStandaloneProgram(exe, root, home, purge); err != nil {
		return err
	}
	if purge {
		fmt.Fprintf(out, "[ok] purged flashcli program and data (%s)\n", paths.Display(home))
	} else {
		fmt.Fprintf(out, "[ok] uninstalled flashcli program; kept data at %s\n", paths.Display(home))
	}
	return nil
}

// removeEmptyDir removes a directory only when it is empty; errors are ignored.
func removeEmptyDir(dir string) {
	if dir == "" || dir == "." || dir == string(filepath.Separator) {
		return
	}
	_ = os.Remove(dir)
}

// standaloneDataEntries are the only children a standalone install owns inside
// its data home. Purging a home that is also the install root removes these
// entries rather than recursively deleting a possibly shared directory.
var standaloneDataEntries = []string{
	"lib", "bundles", "models", "runtimes", "cache", "tools", "logs",
	"src", "python", "setup-cache", "flashserver",
}

var standaloneEnvFiles = []string{
	"mirror.env", "install.env", "python-runtime.env", "runtime.lock",
}

func removeStandaloneDataEntries(home string) error {
	var firstErr error
	for _, name := range standaloneDataEntries {
		if err := os.RemoveAll(filepath.Join(home, name)); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, name := range standaloneEnvFiles {
		p := filepath.Join(home, name)
		if err := os.RemoveAll(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
