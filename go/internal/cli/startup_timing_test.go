package cli

import (
	"regexp"
	"strings"
	"testing"
)

func TestStartupTimerLine(t *testing.T) {
	timer := newStartupTimer()
	timer.mark("bundle")
	timer.mark("runtime")
	line := timer.line()
	if !regexp.MustCompile(`^startup phase=host_prepare elapsed_ms=\d+ bundle_ms=\d+ runtime_ms=\d+$`).MatchString(line) {
		t.Fatalf("line = %q", line)
	}
	env := timer.env()
	if !strings.HasPrefix(env, startupT0Env+"=") || !regexp.MustCompile(`=\d{13}$`).MatchString(env) {
		t.Fatalf("env = %q", env)
	}
}
