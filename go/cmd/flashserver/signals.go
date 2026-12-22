package main

import (
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// signalWatch records the first termination signal so the daemon can log it and,
// after the graceful stop finished, exit with the 128+N status for that signal
// (see exitFromSignal). Handling the signal silently would look identical to a
// clean self-exit: no cause in the log and no status in `systemctl show`.
type signalWatch struct {
	mu  sync.Mutex
	sig os.Signal
	ch  chan os.Signal
}

// watchSignals notifies on SIGINT/SIGTERM and calls stop on the first one.
func watchSignals(stop func()) *signalWatch {
	w := &signalWatch{ch: make(chan os.Signal, 2)}
	signal.Notify(w.ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-w.ch
		w.mu.Lock()
		w.sig = sig
		w.mu.Unlock()
		log.Printf("termination signal %v received; shutting down", sig)
		stop()
	}()
	return w
}

// received returns the signal that asked for the shutdown, or nil.
func (w *signalWatch) received() os.Signal {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sig
}

// close stops the notification channel so the process can re-raise the signal
// with its default disposition.
func (w *signalWatch) close() {
	if w == nil || w.ch == nil {
		return
	}
	signal.Stop(w.ch)
}

// exitCodeForSignal is the shell convention for "died from signal N". It is a
// pure mapping shared by the Unix adapter and the OS-neutral contract tests.
func exitCodeForSignal(s syscall.Signal) int {
	return 128 + int(s)
}
