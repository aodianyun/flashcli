//go:build !windows

package main

// acquireInstanceLock is a no-op outside Windows; systemd units and Linux
// test fixtures already isolate instances by process/unit/home.
func acquireInstanceLock() (func(), error) {
	return func() {}, nil
}
