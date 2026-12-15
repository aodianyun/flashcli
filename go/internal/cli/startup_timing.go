package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// startupT0Env carries the host start time (Unix milliseconds) into the infer
// process, so its startup summary can report the total since `flashcli serve`
// began, not only its own phases.
const startupT0Env = "FLASHCLI_STARTUP_T0_MS"

// startupTimer records the host-side phases of preparing a serve start.
type startupTimer struct {
	start  time.Time
	last   time.Time
	phases []string
}

func newStartupTimer() *startupTimer {
	now := time.Now()
	return &startupTimer{start: now, last: now}
}

// mark closes the current phase under name.
func (t *startupTimer) mark(name string) {
	now := time.Now()
	t.phases = append(t.phases, fmt.Sprintf("%s_ms=%d", name, now.Sub(t.last).Milliseconds()))
	t.last = now
}

// line is the one-line summary written to the serve log before the infer
// process takes over.
func (t *startupTimer) line() string {
	parts := append([]string{
		"startup phase=host_prepare",
		"elapsed_ms=" + strconv.FormatInt(t.last.Sub(t.start).Milliseconds(), 10),
	}, t.phases...)
	return strings.Join(parts, " ")
}

// env is the start-time entry handed to the infer process.
func (t *startupTimer) env() string {
	return startupT0Env + "=" + strconv.FormatInt(t.start.UnixMilli(), 10)
}
