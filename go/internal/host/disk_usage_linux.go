//go:build linux

package host

import (
	"os"
	"syscall"
)

// linuxDiskUsageProvider reads Linux stat data: st_dev + st_ino identify the
// physical file and st_blocks (512-byte units) is its allocated disk usage.
type linuxDiskUsageProvider struct{}

var defaultDiskUsageProvider DiskUsageProvider = linuxDiskUsageProvider{}

func (linuxDiskUsageProvider) FileIdentity(_ string, info os.FileInfo) (FileIdentity, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileIdentity{}, false
	}
	return FileIdentity{Device: uint64(st.Dev), File: uint64(st.Ino)}, true
}

func (linuxDiskUsageProvider) AllocatedBytes(_ string, info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return info.Size()
}
