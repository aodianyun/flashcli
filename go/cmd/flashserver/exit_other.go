//go:build !unix

package main

import "os"

// exitFromSignal keeps the historical clean exit where signal-based exit status
// is not observable by the service manager.
func exitFromSignal(os.Signal) {}
