//go:build windows

package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

const resetWSLProcessQueryScript = "$ErrorActionPreference='Stop'; ConvertTo-Json -InputObject @(Get-Process -Name winget,AppInstallerCLI,wsl -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Id) -Compress"
const resetWSLDistroQueryScript = "$ErrorActionPreference='Stop'; $root='HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Lxss'; $items=@(); if(Test-Path $root) { $items=@(Get-ChildItem $root | Get-ItemProperty | Select-Object DistributionName,BasePath) }; ConvertTo-Json -InputObject $items -Compress"

// resetWSLRecovery is an explicit operator action. It changes transaction
// stages without deleting the records or touching a distro or its VHDX.
func resetWSLRecovery(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	return resetWSLRecoveryWithInstaller(ctx, opts, &i)
}

func resetWSLRecoveryWithInstaller(ctx context.Context, opts Options, i *installer) error {
	if !opts.ConfirmStoreIdle {
		return fmt.Errorf("%w: inspect Microsoft Store downloads and AppX deployment, then pass --confirm-store-idle to authorize manual recovery", ErrWSLUnknown)
	}
	sid, err := validateWSLTargetIdentity(i)
	if err != nil {
		return err
	}
	i.targetSID = sid
	guard, hasGuard, err := readMachineWSLGuard(i)
	if err != nil || !hasGuard {
		return fmt.Errorf("%w: machine WSL recovery record is unavailable (read=%v); nothing was reset", ErrWSLUnknown, err)
	}
	if !strings.EqualFold(guard.TargetSID, sid) || guard.RunID == "" {
		return fmt.Errorf("%w: machine recovery record belongs to another user or has no run ID; nothing was reset", ErrWSLUnknown)
	}
	record, hasRecord, err := readWSLInstallRecord()
	if err != nil {
		return fmt.Errorf("%w: cannot inspect the per-user WSL install record: %v; nothing was reset", ErrWSLUnknown, err)
	}
	if hasRecord && !strings.EqualFold(record.TargetSID, sid) {
		return fmt.Errorf("%w: per-user and machine WSL recovery records belong to different users; nothing was reset", ErrWSLUnknown)
	}
	reconciled := false
	if hasRecord && !strings.EqualFold(record.RunID, guard.RunID) {
		// A failed or cancelled official-path attempt could persist a per-user
		// record and a newer machine guard with different run IDs. The SID check
		// above plus the process/Store/runtime/distro checks below are the safety
		// boundary, so reconcile the run ID instead of blocking recovery forever.
		record.RunID = guard.RunID
		reconciled = true
	}
	if !hasRecord && !strings.HasPrefix(guard.Stage, "official-") && guard.Stage != "preflight-failed" {
		return fmt.Errorf("%w: a WinGet machine guard has no matching per-user record; nothing was reset", ErrWSLUnknown)
	}
	if intent, hasIntent, intentErr := readWSLImportIntent(); intentErr != nil || hasIntent {
		return fmt.Errorf("%w: Ubuntu import recovery state is pending or unreadable (stage=%s read=%v); nothing was reset", ErrWSLUnknown, intent.Stage, intentErr)
	}
	if isMachineUbuntuImportStage(guard.Stage) {
		return fmt.Errorf("%w: an Ubuntu import is pending; package reset cannot clear its guard", ErrWSLUnknown)
	}
	if guard.Stage == "runtime-recovered" || guard.Stage == "wsl-runtime-ready" || guard.Stage == "package-installed" {
		return fmt.Errorf("%w: WSL is recorded as recovered or installed; rerun Setup instead of resetting it", ErrWSLUnknown)
	}
	for _, identity := range [][2]int64{{int64(guard.PID), guard.ProcessCreated}, {int64(record.PID), record.ProcessCreated}} {
		if identity[0] == 0 && identity[1] == 0 {
			continue
		}
		activity, activityErr := processActivityFor(i, int(identity[0]), identity[1])
		if activity != processActivityInactive || activityErr != nil {
			return fmt.Errorf("%w: recorded installer process is active or cannot be verified (%v); nothing was reset", ErrWSLUnknown, activityErr)
		}
	}
	// A missing recorded PID does not prove that no process was launched. Check
	// all current installer processes before accepting the operator's Store check.
	processOutput, err := i.runDiagOutput(ctx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", resetWSLProcessQueryScript)
	if err != nil {
		return fmt.Errorf("%w: cannot check current Store/WSL installer processes: %v; nothing was reset", ErrWSLUnknown, err)
	}
	var processes []int
	if err := json.Unmarshal(processOutput, &processes); err != nil || len(processes) != 0 {
		return fmt.Errorf("%w: Store/WSL installer processes are active or cannot be parsed (processes=%v read=%v); nothing was reset", ErrWSLUnknown, processes, err)
	}
	packageState, err := queryWSLAppxState(ctx, i, sid)
	if err != nil || packageState.present {
		return fmt.Errorf("%w: official WSL AppX registration is present or unknown (%s, query=%v); nothing was reset", ErrWSLUnknown, packageState.detail, err)
	}
	probe := probeWSLRuntime(ctx, i)
	if probe.ready {
		return fmt.Errorf("%w: WSL runtime is usable; rerun Setup to recover it instead of resetting", ErrWSLUnknown)
	}
	registered, err := resetTargetDistroRegistered(ctx, i, opts.Distro)
	if err == nil && registered {
		return fmt.Errorf("%w: target distribution %s is registered; inspect its BasePath and rerun Setup instead of resetting", ErrWSLUnknown, opts.Distro)
	}
	if err != nil {
		return fmt.Errorf("%w: target distribution registration cannot be verified: %v; nothing was reset", ErrWSLUnknown, err)
	}
	previous := guard.Stage
	if hasRecord {
		previousUserStage := record.Stage
		record.Stage = "preflight-failed"
		record.Detail = "manual recovery from " + previousUserStage + ": target SID, process, Store/AppX, runtime and distro state checked; operator confirmed Store idle"
		if reconciled {
			record.Detail += "; reconciled run ID " + record.RunID
		}
		record.UpdatedAt = time.Now().UTC()
		if err := writeWSLInstallRecord(record); err != nil {
			return fmt.Errorf("%w: could not persist the per-user manual recovery: %v", ErrWSLUnknown, err)
		}
	}
	guard.Stage = "preflight-failed"
	guard.UpdatedAt = time.Now().UTC()
	if err := writeMachineWSLGuard(i, guard); err != nil {
		return fmt.Errorf("%w: per-user recovery was saved, but machine recovery remains unresolved: %v", ErrWSLUnknown, err)
	}
	i.printf("WSL recovery stage %s reset to preflight-failed for SID %s; original logs and transaction IDs were preserved. Rerun Setup.\n", previous, sid)
	return nil
}

func resetTargetDistroRegistered(ctx context.Context, i *installer, name string) (bool, error) {
	output, err := i.runDiagOutput(ctx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", resetWSLDistroQueryScript)
	if err != nil {
		return false, err
	}
	var entries []struct {
		DistributionName string
		BasePath         string
	}
	if err := json.Unmarshal(output, &entries); err != nil {
		return false, err
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.DistributionName, name) {
			if entry.BasePath == "" {
				return false, fmt.Errorf("target WSL distro has an empty BasePath")
			}
			return true, nil
		}
	}
	return false, nil
}
