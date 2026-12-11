//go:build windows

package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	wslInstallGuardVersion = 1
	wslInstallGuardKey     = `SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard`
	wslInstallGuardValue   = "State"
)

var (
	advapi32WSLGuard       = syscall.NewLazyDLL("advapi32.dll")
	regCreateKeyExWSLGuard = advapi32WSLGuard.NewProc("RegCreateKeyExW")
	regSetValueExWSLGuard  = advapi32WSLGuard.NewProc("RegSetValueExW")
	regFlushKeyWSLGuard    = advapi32WSLGuard.NewProc("RegFlushKey")
	convertSDDLWSLGuard    = advapi32WSLGuard.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	localFreeWSLGuard      = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")
)

func readMachineWSLGuard(i *installer) (wslInstallGuard, bool, error) {
	if i.readMachineGuard != nil {
		return i.readMachineGuard()
	}
	return readMachineWSLGuardRegistry()
}

func writeMachineWSLGuard(i *installer, guard wslInstallGuard) error {
	if i.writeMachineGuard != nil {
		return i.writeMachineGuard(guard)
	}
	return writeMachineWSLGuardRegistry(guard)
}

func machineGuardForRecord(record wslInstallRecord, stage string) wslInstallGuard {
	return wslInstallGuard{
		Version:        wslInstallGuardVersion,
		RunID:          record.RunID,
		TargetSID:      record.TargetSID,
		Stage:          stage,
		UpdatedAt:      timeNowUTC(),
		PID:            record.PID,
		ProcessCreated: record.ProcessCreated,
	}
}

func beginOfficialWSLGuard(i *installer) (*wslInstallGuard, error) {
	if i.targetSID == "" {
		return nil, nil
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil {
		return nil, fmt.Errorf("read machine recovery state before the official WSL path: %w", err)
	}
	if ok {
		switch guard.Stage {
		case "preflight-failed", "package-installed", "wsl-runtime-ready", "component-prepared", "ubuntu-ready", "runtime-recovered":
			// ensureWSLWithPolicy already checked the prior state and target SID.
		default:
			return nil, fmt.Errorf("refusing to replace unresolved machine recovery stage %q", guard.Stage)
		}
	}
	// Keep the per-user record on the same RunID as the machine guard. Creating a
	// fresh record here used to leave the two records disagreeing after a failed
	// or cancelled official-path attempt, and resetWSLRecovery then refused the
	// mismatch forever.
	record, hasRecord, err := readWSLInstallRecord()
	if err != nil {
		return nil, fmt.Errorf("read the per-user WSL recovery record: %w", err)
	}
	if hasRecord && !strings.EqualFold(record.TargetSID, i.targetSID) {
		return nil, fmt.Errorf("the per-user WSL recovery record belongs to another target user")
	}
	if !hasRecord {
		record, err = newWSLInstallRecord(i.targetSID, "official-running")
		if err != nil {
			return nil, err
		}
	} else {
		record.Stage = "official-running"
		record.UpdatedAt = time.Now().UTC()
	}
	if err := writeWSLInstallRecord(record); err != nil {
		return nil, fmt.Errorf("persist per-user recovery state before the official WSL path: %w", err)
	}
	guard = machineGuardForRecord(record, "official-running")
	if err := writeMachineWSLGuard(i, guard); err != nil {
		return nil, fmt.Errorf("persist machine recovery state before the official WSL path: %w", err)
	}
	return &guard, nil
}

func finishOfficialWSLGuard(i *installer, guard *wslInstallGuard, stage string) error {
	if guard == nil {
		return nil
	}
	guard.Stage = stage
	guard.UpdatedAt = time.Now().UTC()
	// Update the per-user record first so a failure to write the machine guard
	// leaves both records on the same RunID and resetWSLRecovery can still run.
	if record, ok, err := readWSLInstallRecord(); err == nil && ok && strings.EqualFold(record.RunID, guard.RunID) {
		record.Stage = stage
		record.UpdatedAt = guard.UpdatedAt
		if err := writeWSLInstallRecord(record); err != nil {
			return fmt.Errorf("persist per-user recovery state after the official WSL path: %w", err)
		}
	}
	if err := writeMachineWSLGuard(i, *guard); err != nil {
		return fmt.Errorf("persist machine recovery state after the official WSL path: %w", err)
	}
	return nil
}

func runOfficialWSLPath(i *installer, run func() error) error {
	guard, err := beginOfficialWSLGuard(i)
	if err != nil {
		return fmt.Errorf("%w: %v; no official WSL command was started", ErrWSLUnknown, err)
	}
	runErr := run()
	stage := "unknown"
	switch {
	case runErr == nil:
		stage = "wsl-runtime-ready"
	case errors.Is(runErr, ErrRebootRequired):
		stage = "component-prepared"
	case errors.Is(runErr, ErrWSLUnsupported):
		// The compatibility path returns this only before starting an install
		// command, after its CLI and feature checks have completed.
		stage = "preflight-failed"
	}
	if err := finishOfficialWSLGuard(i, guard, stage); err != nil {
		return fmt.Errorf("%w: official WSL path returned %v, but its machine recovery state could not be updated: %v", ErrWSLUnknown, runErr, err)
	}
	return runErr
}

func beginUbuntuImportGuard(i *installer, intent wslImportIntent) error {
	if i.targetSID == "" {
		return errors.New("target user SID is unavailable for the Ubuntu import guard")
	}
	if !strings.EqualFold(intent.TargetSID, i.targetSID) || intent.RunID == "" || !validWSLImportStage(intent.Stage) {
		return errors.New("Ubuntu import intent does not match the target user or a supported stage")
	}
	return writeMachineWSLGuard(i, wslInstallGuard{
		Version: wslInstallGuardVersion, RunID: intent.RunID, TargetSID: intent.TargetSID,
		Stage: machineUbuntuImportStage(intent.Stage), UpdatedAt: time.Now().UTC(),
	})
}

func updateUbuntuImportGuard(i *installer, intent wslImportIntent) error {
	if intent.RunID == "" || !strings.EqualFold(intent.TargetSID, i.targetSID) || !validWSLImportStage(intent.Stage) {
		return errors.New("Ubuntu import intent does not match the target user or a supported stage")
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil {
		return err
	}
	if !ok || !strings.EqualFold(guard.RunID, intent.RunID) || !strings.EqualFold(guard.TargetSID, intent.TargetSID) {
		return errors.New("machine Ubuntu import guard no longer matches the import intent")
	}
	guard.Stage = machineUbuntuImportStage(intent.Stage)
	guard.UpdatedAt = time.Now().UTC()
	return writeMachineWSLGuard(i, guard)
}

func machineUbuntuImportStage(stage string) string {
	switch stage {
	case "prepared":
		return "ubuntu-import-prepared"
	case "import-starting":
		return "ubuntu-import-starting"
	case "import-finished":
		return "ubuntu-import-finished"
	case "import-running":
		return "ubuntu-import-running"
	default:
		return ""
	}
}

func isMachineUbuntuImportStage(stage string) bool {
	switch stage {
	case "ubuntu-import-prepared", "ubuntu-import-starting", "ubuntu-import-finished", "ubuntu-import-running":
		return true
	default:
		return false
	}
}

func finishUbuntuImportGuard(i *installer, runID ...string) error {
	if i.targetSID == "" {
		return nil
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil {
		return err
	}
	if !ok || !isMachineUbuntuImportStage(guard.Stage) {
		return nil
	}
	if !strings.EqualFold(guard.TargetSID, i.targetSID) {
		return errors.New("machine Ubuntu import guard belongs to another target user")
	}
	if len(runID) > 0 && runID[0] != "" && !strings.EqualFold(guard.RunID, runID[0]) {
		return errors.New("machine Ubuntu import guard changed before completion; preserve it for inspection")
	}
	guard.Stage = "ubuntu-ready"
	guard.UpdatedAt = time.Now().UTC()
	return writeMachineWSLGuard(i, guard)
}

func clearNoEffectUbuntuImportGuard(i *installer, intent wslImportIntent) error {
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil || !ok {
		return err
	}
	if !isMachineUbuntuImportStage(guard.Stage) || !strings.EqualFold(guard.RunID, intent.RunID) || !strings.EqualFold(guard.TargetSID, intent.TargetSID) {
		return errors.New("machine Ubuntu import guard no longer matches the unstarted import intent")
	}
	guard.Stage = "wsl-runtime-ready"
	guard.UpdatedAt = time.Now().UTC()
	return writeMachineWSLGuard(i, guard)
}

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

func timeNowUTC() time.Time { return time.Now().UTC() }
