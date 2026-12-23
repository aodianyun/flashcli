//go:build !linux && !windows

package gpu

// HostMemory has no native adapter on this platform; consumers get the stable
// zero snapshot instead of an error.
func HostMemory() MemorySnapshot { return MemorySnapshot{} }
