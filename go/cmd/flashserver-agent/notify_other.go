//go:build !unix

package main

import "time"

// The Windows agent is started by a logon task, not systemd, so there is no
// notify socket or watchdog deadline.
func notifySystemd(string) error { return nil }
func notifyReady() error         { return nil }
func watchdogInterval() time.Duration {
	return 0
}
