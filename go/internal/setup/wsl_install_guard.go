package setup

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	wslInstallGuardVersion = 1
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

func timeNowUTC() time.Time { return time.Now().UTC() }
