//go:build !linux && !windows

package host

import "os"

// logicalDiskUsageProvider is the fallback for platforms without a stat
// adapter. The OS exposes neither a stable file identity nor allocated bytes,
// so the contract is: charge the logical size and never deduplicate (count
// every directory entry). Hard-linked files may therefore be counted more
// than once on these platforms.
type logicalDiskUsageProvider struct{}

var defaultDiskUsageProvider DiskUsageProvider = logicalDiskUsageProvider{}

func (logicalDiskUsageProvider) FileIdentity(string, os.FileInfo) (FileIdentity, bool) {
	return FileIdentity{}, false
}

func (logicalDiskUsageProvider) AllocatedBytes(_ string, info os.FileInfo) int64 {
	return info.Size()
}
