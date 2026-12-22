//go:build windows

package host

import (
	"os"
	"syscall"
	"unsafe"
)

// windowsDiskUsageProvider reads Windows storage facts. os.FileInfo.Sys() on
// Windows is *syscall.Win32FileAttributeData, which has no file index, so the
// identity is queried from the file handle (the same metadata os.SameFile
// compares): volume serial number plus 64-bit file index.
type windowsDiskUsageProvider struct{}

var defaultDiskUsageProvider DiskUsageProvider = windowsDiskUsageProvider{}

func (windowsDiskUsageProvider) FileIdentity(path string, _ os.FileInfo) (FileIdentity, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return FileIdentity{}, false
	}
	// Query the reparse point itself (like os.Stat/os.SameFile) and keep the
	// share mode compatible with other handles that already have the file open.
	h, err := syscall.CreateFile(
		p,
		0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return FileIdentity{}, false
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return FileIdentity{}, false
	}
	return FileIdentity{
		Device: uint64(info.VolumeSerialNumber),
		File:   uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
	}, true
}

var getCompressedFileSizeW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")

// AllocatedBytes charges the file's on-disk allocation. GetCompressedFileSizeW
// accounts for cluster rounding, compression and sparse files. If the OS or
// filesystem cannot report it, the documented fallback is the logical size.
func (windowsDiskUsageProvider) AllocatedBytes(path string, info os.FileInfo) int64 {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return info.Size()
	}
	var high uint32
	low, _, callErr := getCompressedFileSizeW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&high)),
	)
	if low == 0xFFFFFFFF && callErr != syscall.Errno(0) {
		return info.Size()
	}
	size := int64(high)<<32 | int64(uint32(low))
	if size < 0 {
		return info.Size()
	}
	return size
}
