//go:build windows

package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

const (
	wslInstallGuardKey   = `SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard`
	wslInstallGuardValue = "State"
)

var (
	advapi32WSLGuard       = syscall.NewLazyDLL("advapi32.dll")
	regCreateKeyExWSLGuard = advapi32WSLGuard.NewProc("RegCreateKeyExW")
	regSetValueExWSLGuard  = advapi32WSLGuard.NewProc("RegSetValueExW")
	regFlushKeyWSLGuard    = advapi32WSLGuard.NewProc("RegFlushKey")
	convertSDDLWSLGuard    = advapi32WSLGuard.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	localFreeWSLGuard      = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")
)

func readMachineWSLGuardRegistry() (wslInstallGuard, bool, error) {
	keyPath, err := syscall.UTF16PtrFromString(wslInstallGuardKey)
	if err != nil {
		return wslInstallGuard{}, false, err
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.Handle(syscall.HKEY_LOCAL_MACHINE), keyPath, 0, syscall.KEY_QUERY_VALUE|syscall.KEY_WOW64_64KEY, &key); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return wslInstallGuard{}, false, nil
		}
		return wslInstallGuard{}, false, fmt.Errorf("open machine WSL recovery key: %w", err)
	}
	defer syscall.RegCloseKey(key)

	valueName, err := syscall.UTF16PtrFromString(wslInstallGuardValue)
	if err != nil {
		return wslInstallGuard{}, false, err
	}
	var valueType uint32
	var byteCount uint32
	if err := syscall.RegQueryValueEx(key, valueName, nil, &valueType, nil, &byteCount); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return wslInstallGuard{}, false, nil
		}
		return wslInstallGuard{}, false, fmt.Errorf("query machine WSL recovery record size: %w", err)
	}
	if valueType != syscall.REG_SZ || byteCount == 0 || byteCount > 32<<10 {
		return wslInstallGuard{}, true, errors.New("machine WSL recovery record has an unsupported type or size")
	}
	buffer := make([]uint16, (byteCount+1)/2)
	if err := syscall.RegQueryValueEx(key, valueName, nil, &valueType, (*byte)(unsafe.Pointer(&buffer[0])), &byteCount); err != nil {
		return wslInstallGuard{}, true, fmt.Errorf("read machine WSL recovery record: %w", err)
	}
	var guard wslInstallGuard
	if err := json.Unmarshal([]byte(syscall.UTF16ToString(buffer)), &guard); err != nil {
		return wslInstallGuard{}, true, fmt.Errorf("parse machine WSL recovery record: %w", err)
	}
	if guard.Version != wslInstallGuardVersion || guard.RunID == "" || guard.TargetSID == "" || guard.Stage == "" {
		return wslInstallGuard{}, true, errors.New("machine WSL recovery record is incomplete or unsupported")
	}
	return guard, true, nil
}

func writeMachineWSLGuardRegistry(guard wslInstallGuard) error {
	if guard.Version != wslInstallGuardVersion || guard.RunID == "" || guard.TargetSID == "" || guard.Stage == "" {
		return errors.New("refusing to persist an incomplete machine WSL recovery record")
	}
	data, err := json.Marshal(guard)
	if err != nil {
		return err
	}
	if len(data) > 16<<10 {
		return errors.New("machine WSL recovery record exceeds the size limit")
	}

	securityDescriptor, err := wslInstallGuardSecurityDescriptor()
	if err != nil {
		return err
	}
	defer localFreeWSLGuard.Call(securityDescriptor)
	securityAttributes := syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: securityDescriptor,
	}
	keyPath, err := syscall.UTF16PtrFromString(wslInstallGuardKey)
	if err != nil {
		return err
	}
	var key syscall.Handle
	var disposition uint32
	created, _, _ := regCreateKeyExWSLGuard.Call(
		uintptr(syscall.HKEY_LOCAL_MACHINE), uintptr(unsafe.Pointer(keyPath)), 0, 0, 0,
		uintptr(syscall.KEY_ALL_ACCESS|syscall.KEY_WOW64_64KEY), uintptr(unsafe.Pointer(&securityAttributes)),
		uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disposition)),
	)
	if created != 0 {
		return fmt.Errorf("create machine WSL recovery key: %w", syscall.Errno(created))
	}
	defer syscall.RegCloseKey(key)

	valueName, err := syscall.UTF16PtrFromString(wslInstallGuardValue)
	if err != nil {
		return err
	}
	encoded, err := syscall.UTF16FromString(string(data))
	if err != nil {
		return err
	}
	set, _, _ := regSetValueExWSLGuard.Call(
		uintptr(key), uintptr(unsafe.Pointer(valueName)), 0, uintptr(syscall.REG_SZ),
		uintptr(unsafe.Pointer(&encoded[0])), uintptr(len(encoded)*2),
	)
	if set != 0 {
		return fmt.Errorf("write machine WSL recovery record: %w", syscall.Errno(set))
	}
	flushed, _, _ := regFlushKeyWSLGuard.Call(uintptr(key))
	if flushed != 0 {
		return fmt.Errorf("flush machine WSL recovery record: %w", syscall.Errno(flushed))
	}
	return nil
}

func wslInstallGuardSecurityDescriptor() (uintptr, error) {
	const sddl = "D:P(A;;KA;;;SY)(A;;KA;;;BA)(A;;KR;;;BU)"
	text, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return 0, err
	}
	var descriptor uintptr
	result, _, callErr := convertSDDLWSLGuard.Call(
		uintptr(unsafe.Pointer(text)), 1, uintptr(unsafe.Pointer(&descriptor)), 0,
	)
	if result == 0 {
		return 0, fmt.Errorf("create machine WSL recovery ACL: %w", callErr)
	}
	return descriptor, nil
}
