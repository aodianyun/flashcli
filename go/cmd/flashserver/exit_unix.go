//go:build unix

package main

import (
	"os"
	"syscall"
)

// exitFromSignal makes the process exit with the shell convention for "died from
// signal N" (130 for SIGINT, 143 for SIGTERM) instead of a plain 0, so
// `systemctl show` records how the daemon ended.
//
// The exit is a plain os.Exit on purpose: re-raising the signal depends on the
// Go runtime's asynchronous signal-handler reset and is not deterministic (the
// pending SIGTERM is then delivered to the signal channel instead of the default
// action). The unit declares these two statuses in SuccessExitStatus=, so a
// requested `systemctl stop` still reports "Deactivated successfully" while a
// real crash (SIGSEGV/SIGABRT, or a SIGKILL that systemd reports directly) stays
// a failure.
func exitFromSignal(sig os.Signal) {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return
	}
	os.Exit(exitCodeForSignal(s))
}

// exitCodeForSignal is the shell convention for "died from signal N".
func exitCodeForSignal(s syscall.Signal) int {
	return 128 + int(s)
}
