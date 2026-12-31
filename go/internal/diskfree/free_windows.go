//go:build windows

package diskfree

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
)

func free(path string) (int64, error) {
	s, err := space(path)
	return s.Free, err
}

func space(path string) (Space, error) {
	volume := filepath.VolumeName(path)
	if volume == "" {
		volume = "C:"
	}
	root, err := syscall.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return Space{}, err
	}
	var avail, total, totalFree uint64
	ok, _, callErr := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ok == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return Space{}, callErr
		}
		return Space{}, syscall.EINVAL
	}
	used := int64(total) - int64(avail)
	if used < 0 {
		used = 0
	}
	return Space{Total: int64(total), Used: used, Free: int64(avail)}, nil
}
