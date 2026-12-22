//go:build !windows

package modelrun

// attachTreeJob is a no-op on Unix, where configureChildProcess creates a
// process group and interruptChild/killChild signal the group.
func (p *process) attachTreeJob() {}
