//go:build windows

package diskfree

import (
	"path/filepath"
	"syscall"
)

func free(path string) (int64, error) {
	volume := filepath.VolumeName(path)
	if volume == "" {
		volume = "C:"
	}
	root, err := syscall.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return 0, err
	}
	var avail, total, totalFree uint64
	if err := syscall.GetDiskFreeSpaceEx(root, &avail, &total, &totalFree); err != nil {
		return 0, err
	}
	return int64(avail), nil
}
