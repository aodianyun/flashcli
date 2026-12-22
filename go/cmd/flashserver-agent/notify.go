package main

import (
	"strconv"
	"strings"
	"time"
)

// parseWatchdogInterval converts systemd's WATCHDOG_USEC deadline into the
// interval at which the agent sends WATCHDOG=1 (one third, with a one second
// minimum). Zero means no watchdog is configured. It is pure parsing shared by
// the Unix adapter and the OS-neutral contract tests.
func parseWatchdogInterval(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	usec, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || usec <= 0 {
		return 0
	}
	interval := time.Duration(usec) * time.Microsecond / 3
	if interval < time.Second {
		interval = time.Second
	}
	return interval
}
