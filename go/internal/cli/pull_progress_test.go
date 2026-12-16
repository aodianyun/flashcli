package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/host"
)

func TestPullProgressPrinterNonTTYMilestones(t *testing.T) {
	var buf bytes.Buffer
	p := newPullProgressPrinter(&buf)
	p.tty = false
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }

	for pct := 0; pct <= 100; pct++ {
		p.Event(host.PullEvent{
			Phase:   "bundle",
			Message: fmt.Sprintf("26/27 files  36.0 MiB/44.0 MiB  %d%%", pct),
		})
	}
	p.Flush()
	text := buf.String()
	if n := strings.Count(text, "\n"); n != 11 {
		t.Fatalf("non-TTY progress lines = %d, want 11 milestones:\n%s", n, text)
	}
	if strings.Contains(text, " 5%") {
		t.Fatalf("non-TTY progress printed a non-milestone:\n%s", text)
	}
	for _, want := range []string{" 0%", " 10%", " 50%", " 100%"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in non-TTY output:\n%s", want, text)
		}
	}
}

func TestPullProgressPrinterTTYUpdatesInPlace(t *testing.T) {
	var buf bytes.Buffer
	p := newPullProgressPrinter(&buf)
	p.tty = true
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }

	p.Event(host.PullEvent{Phase: "bundle", Message: "26/27 files  36.0 MiB/44.0 MiB  10%"})
	now = now.Add(20 * time.Millisecond)
	p.Event(host.PullEvent{Phase: "bundle", Message: "26/27 files  40.0 MiB/44.0 MiB  91%"})
	now = now.Add(200 * time.Millisecond)
	p.Event(host.PullEvent{Phase: "bundle", Message: "26/27 files  44.0 MiB/44.0 MiB  100%  done"})
	p.Event(host.PullEvent{Phase: "runtime", Message: "runtime ready"})
	p.Flush()

	text := buf.String()
	if !strings.Contains(text, "\r\x1b[K[bundle]") {
		t.Fatalf("TTY progress did not use in-place redraw: %q", text)
	}
	if strings.Contains(text, "91%") {
		t.Fatalf("throttled TTY update leaked: %q", text)
	}
	if !strings.Contains(text, "\n[runtime] runtime ready\n") {
		t.Fatalf("normal event did not finish the progress line: %q", text)
	}
	if strings.Count(text, "\n") != 2 {
		t.Fatalf("TTY progress emitted extra newlines: %q", text)
	}
}

func TestPullProgressPrinterQuiet(t *testing.T) {
	var buf bytes.Buffer
	p := newPullProgressPrinter(&buf)
	p.quiet = true
	p.Event(host.PullEvent{Phase: "weights", Message: "downloading weights"})
	p.Event(host.PullEvent{Phase: "weights", Message: "1/1 files  1.0 MiB/1.0 MiB  100%  done"})
	p.Flush()
	if buf.Len() != 0 {
		t.Fatalf("quiet printer wrote %q", buf.String())
	}
}
