package cli

import (
	"bufio"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aodianyun/flashcli/go/internal/host"
	pathutil "github.com/aodianyun/flashcli/go/internal/paths"
)

// confirmCleanup prints the exact paths that will be removed and asks for
// confirmation. --yes skips the prompt and its pre-delete size walk;
// non-interactive runs must pass it.
func confirmCleanup(cmd *cobra.Command, paths []string, yes bool) ([]string, error) {
	out := cmd.OutOrStdout()
	paths = existingPaths(paths)
	if len(paths) == 0 {
		fmt.Fprintln(out, "No matching cache entries to remove.")
		return nil, nil
	}
	fmt.Fprintf(out, "Will remove %d path(s):\n", len(paths))
	if yes {
		// Sizing is a full recursive walk of every target. Script callers using
		// --yes already decided to remove and do not need a pre-delete scan.
		for _, p := range paths {
			fmt.Fprintf(out, "  %s\n", pathutil.Display(p))
		}
		return paths, nil
	}
	for _, p := range paths {
		fmt.Fprintf(out, "  %s  (%s)\n", pathutil.Display(p), humanSize(host.PathBytes(p)))
	}
	fmt.Fprint(out, "Continue? [y/N]: ")
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(out, "Aborted (confirmation required; use --yes).")
		return nil, ErrFailed
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return paths, nil
	default:
		fmt.Fprintln(out, "Aborted.")
		return nil, nil
	}
}

func existingPaths(paths []string) []string {
	out := host.ExistingPaths(paths)
	sort.Strings(out)
	return out
}

func removePaths(cmd *cobra.Command, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	printer := &cleanupProgressPrinter{out: cmd.OutOrStdout(), tty: writerIsTerminal(cmd.OutOrStdout()), lastPct: -1}
	err := host.RemovePathsWithProgress(paths, printer.Update)
	printer.Finish()
	if err != nil {
		return failed(cmd, err)
	}
	for _, p := range paths {
		fmt.Fprintf(cmd.OutOrStdout(), "Removed %s\n", pathutil.Display(p))
	}
	return nil
}

type cleanupProgressPrinter struct {
	out     interface{ Write([]byte) (int, error) }
	tty     bool
	lastAt  time.Time
	lastPct int
	active  bool
}

func (p *cleanupProgressPrinter) Update(done, total int64) {
	if total <= 0 {
		return
	}
	pct := int(done * 100 / total)
	if pct > 100 {
		pct = 100
	}
	now := time.Now()
	if p.active {
		if p.tty {
			if pct < 100 && now.Sub(p.lastAt) < 100*time.Millisecond {
				return
			}
		} else if pct < 100 && pct < p.lastPct+10 && now.Sub(p.lastAt) < 10*time.Second {
			return
		}
	}
	line := fmt.Sprintf("Removing... %d/%d (%d%%)", done, total, pct)
	if p.tty {
		fmt.Fprintf(p.out, "\r\x1b[K%s", line)
	} else {
		fmt.Fprintln(p.out, line)
	}
	p.active = true
	p.lastAt = now
	p.lastPct = pct
}

func (p *cleanupProgressPrinter) Finish() {
	if p.tty && p.active {
		fmt.Fprintln(p.out)
	}
	p.active = false
}
