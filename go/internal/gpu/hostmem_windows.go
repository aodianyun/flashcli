//go:build windows

package gpu

import (
	"syscall"
	"unsafe"
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var globalMemoryStatusEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// HostMemory reads the native Windows physical memory snapshot.
func HostMemory() MemorySnapshot {
	var st memoryStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if ok == 0 {
		return MemorySnapshot{}
	}
	return combineWindowsMemory(st.TotalPhys, st.AvailPhys, st.TotalPageFile, st.AvailPageFile)
}
