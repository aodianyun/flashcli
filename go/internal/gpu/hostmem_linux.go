//go:build linux

package gpu

// HostMemory reads /proc/meminfo and the container cgroup memory limit.
func HostMemory() MemorySnapshot {
	return hostMemoryAt("/proc/meminfo", "/sys/fs/cgroup")
}
