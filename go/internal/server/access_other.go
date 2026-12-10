//go:build !linux

package server

import "os"

// accessModes is the portable fallback used only outside Linux (development
// builds). Linux uses access(2) so the answer matches the service account.
func accessModes(path string, isDir bool) (readable, writable bool) {
	f, err := os.Open(path)
	if err == nil {
		readable = true
		_ = f.Close()
	}
	// A directory cannot be opened O_WRONLY even when writable, so only files
	// can be probed this way. Never truncate: O_WRONLY alone has no O_TRUNC.
	if !isDir {
		wf, werr := os.OpenFile(path, os.O_WRONLY, 0)
		if werr == nil {
			writable = true
			_ = wf.Close()
		}
	}
	return readable, writable
}
