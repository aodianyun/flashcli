package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/host"
)

const (
	pullTTYInterval    = 100 * time.Millisecond
	pullTickerInterval = 15 * time.Second
	pullMilestonePct   = 10
)

// pullProgressPrinter renders host.Pull events for the CLI console. It is the
// only writer for pull progress: shared packages emit structured progress to
// the context sink and never print to stdout/stderr themselves. Interactive
// terminals update one progress line in place; non-TTY output (logs/CI) prints
// sparse 10% milestones. Service logs stay on the flashserver logging path.
type pullProgressPrinter struct {
	out   io.Writer
	tty   bool
	quiet bool
	now   func() time.Time

	phase        string
	lastProgress time.Time
	lastPct      int
	active       bool
}

func newPullProgressPrinter(out io.Writer) *pullProgressPrinter {
	return &pullProgressPrinter{
		out: out, tty: writerIsTerminal(out), now: time.Now, lastPct: -1,
	}
}

func writerIsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func (p *pullProgressPrinter) Event(ev host.PullEvent) {
	if p == nil || p.quiet || strings.TrimSpace(ev.Message) == "" {
		return
	}
	msg := ev.Message
	now := p.now()
	if pullMessageIsProgress(msg) {
		pct, hasPct := pullMessagePercent(msg)
		samePhase := p.phase == ev.Phase
		if p.tty {
			force := !samePhase || !p.active || strings.Contains(msg, "done")
			if !force && now.Sub(p.lastProgress) < pullTTYInterval {
				return
			}
			if !samePhase {
				p.phase = ev.Phase
				p.lastPct = -1
			}
			fmt.Fprintf(p.out, "\r\033[K[%s] %s", ev.Phase, msg)
			p.active = true
			p.lastProgress = now
			if hasPct {
				p.lastPct = pct
			}
			return
		}
		// Non-TTY: report a milestone or heartbeat, plus the final state.
		// A percent decrease means a new package/stage restarted, so report it.
		final := strings.Contains(msg, "done") || (hasPct && pct >= 100)
		if samePhase && !final && hasPct && p.lastPct >= 0 && pct >= p.lastPct &&
			pct < p.lastPct+pullMilestonePct && now.Sub(p.lastProgress) < pullTickerInterval {
			return
		}
		if samePhase && !final && !hasPct && now.Sub(p.lastProgress) < pullTickerInterval {
			return
		}
		p.phase = ev.Phase
		p.lastProgress = now
		if hasPct {
			p.lastPct = pct
		} else {
			p.lastPct = -1
		}
		p.writeLine(ev.Phase, msg)
		return
	}
	if p.active {
		fmt.Fprintln(p.out)
		p.active = false
	}
	p.phase = ev.Phase
	p.lastPct = -1
	p.lastProgress = now
	p.writeLine(ev.Phase, msg)
}

func (p *pullProgressPrinter) Flush() {
	if p != nil && p.active {
		fmt.Fprintln(p.out)
		p.active = false
	}
}

func (p *pullProgressPrinter) writeLine(phase, msg string) {
	fmt.Fprintf(p.out, "[%s] %s\n", phase, msg)
}

func pullMessageIsProgress(msg string) bool {
	return strings.Contains(msg, "%") ||
		strings.Contains(msg, "MiB/") ||
		strings.Contains(msg, "GiB/") ||
		strings.Contains(msg, "KiB/")
}

func pullMessagePercent(msg string) (int, bool) {
	for _, token := range strings.Fields(msg) {
		value, ok := strings.CutSuffix(strings.Trim(token, ","), "%")
		if !ok {
			continue
		}
		pct, err := strconv.Atoi(value)
		if err != nil {
			continue
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		return pct, true
	}
	return 0, false
}
