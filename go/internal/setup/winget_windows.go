//go:build windows

package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	wingetInstallerPackageName = "Microsoft.DesktopAppInstaller"
	wingetInstallerFamily      = "Microsoft.DesktopAppInstaller_8wekyb3d8bbwe"
	wslStorePackageName        = "MicrosoftCorporationII.WindowsSubsystemForLinux"
	wslStorePackageFamily      = "MicrosoftCorporationII.WindowsSubsystemForLinux_8wekyb3d8bbwe"
	wslStoreProductID          = "9P9TQF7MRM4R"
)

type wingetEntry struct {
	Name              string `json:"name"`
	PackageFamilyName string `json:"packageFamilyName"`
	Publisher         string `json:"publisher"`
	InstallLocation   string `json:"installLocation"`
	Executable        string `json:"executable"`
	SignatureStatus   string `json:"signatureStatus"`
	SignerSubject     string `json:"signerSubject"`
}

type wslAppxUserInfo struct {
	UserSID      string `json:"userSID"`
	InstallState string `json:"installState"`
}

type wslAppxEntry struct {
	Name                          string            `json:"name"`
	PackageFamilyName             string            `json:"packageFamilyName"`
	Publisher                     string            `json:"publisher"`
	Status                        string            `json:"status"`
	TargetSID                     string            `json:"targetSID"`
	RegistrationSource            string            `json:"registrationSource"`
	PackageUserInformationPresent bool              `json:"packageUserInformationPresent"`
	PackageUserInformation        []wslAppxUserInfo `json:"packageUserInformation"`
}

type wslAppxState struct {
	present bool
	healthy bool
	detail  string
}

func validateWSLTargetIdentity(i *installer) (string, error) {
	identity := i.identity
	if identity == nil {
		identity = currentAndInteractiveUserSIDs
	}
	currentSID, interactiveSID, err := identity()
	if err != nil {
		return "", fmt.Errorf("%w: could not verify the target Windows user identity: %v", ErrWSLUnknown, err)
	}
	if currentSID == "" || interactiveSID == "" || !strings.EqualFold(currentSID, interactiveSID) {
		return "", fmt.Errorf("%w: elevated Setup is running as SID %q, while the interactive target user is SID %q; close Setup and rerun it from the WSL-owning account", ErrWSLUnknown, currentSID, interactiveSID)
	}
	i.printf("Verified WSL target user SID: %s\n", currentSID)
	return currentSID, nil
}

func prepareVMPForWSL2(ctx context.Context, i *installer, policy wslPolicy) error {
	i.printf("Preparing Windows system components required for WSL2 Guest startup\n")
	states, err := queryWSLFeatureStates(ctx, i, policy)
	if err != nil {
		return fmt.Errorf("%w: could not verify WSL2 Windows component state: %v", ErrWSLUnknown, err)
	}
	if hasPendingWSLFeature(states) {
		return fmt.Errorf("%w: a WSL Windows feature is pending; restart Windows and run Setup again", ErrRebootRequired)
	}
	if !featureNeedsEnable(states["VirtualMachinePlatform"]) {
		return nil
	}
	i.printf("Preparing Windows system component VirtualMachinePlatform\n")
	if _, err := enableMissingWSLFeatures(ctx, i, policy, []string{"VirtualMachinePlatform"}); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: enabling VirtualMachinePlatform timed out: %v", ErrWSLTimeout, err)
		}
		return fmt.Errorf("prepare VirtualMachinePlatform: %w", err)
	}
	return fmt.Errorf("%w: VirtualMachinePlatform was enabled; restart Windows and run Setup again", ErrRebootRequired)
}

func installWSLFromStore(ctx context.Context, i *installer, policy wslPolicy, targetSID string) error {
	preflightCtx, cancelPreflight := context.WithTimeout(ctx, policy.commandTimeout)
	path, err := discoverTrustedWinget(preflightCtx, i)
	cancelPreflight()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fallbackBeforeWinget(ctx, i, policy, targetSID, "trusted WinGet entry unavailable: "+err.Error())
	}
	preflightCtx, cancelPreflight = context.WithTimeout(ctx, policy.commandTimeout)
	flags, err := inspectWingetFlags(preflightCtx, i, path)
	cancelPreflight()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fallbackBeforeWinget(ctx, i, policy, targetSID, "installed WinGet does not support the required silent arguments: "+err.Error())
	}

	record, err := newWSLInstallRecord(targetSID, "winget-prepared")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrWSLUnknown, err)
	}
	args := wingetInstallArgs(flags)
	record.Command = append([]string{path}, args...)
	logPath, err := newWingetRunLogPath(record.RunID)
	if err != nil {
		return fmt.Errorf("%w: %v; no WSL package installer was started", ErrWSLUnknown, err)
	}
	record.LogPath = logPath
	record.Detail = "all required WinGet options were confirmed from this user's installed version"
	guard := machineGuardForRecord(record, "winget-prepared")
	if err := writeMachineWSLGuard(i, guard); err != nil {
		return fmt.Errorf("%w: could not persist machine-wide WSL recovery state: %v; WinGet was not started", ErrWSLUnknown, err)
	}
	if err := writeWSLInstallRecord(record); err != nil {
		guard.Stage = "preflight-failed"
		guard.UpdatedAt = time.Now().UTC()
		_ = writeMachineWSLGuard(i, guard)
		return fmt.Errorf("%w: could not persist the WSL install recovery record: %v; no WSL package installer was started", ErrWSLUnknown, err)
	}

	i.printf("Installing official WSL package through Microsoft Store using WinGet\n")
	i.printf("WinGet diagnostics: %s\n", logPath)
	activeStep.mu.Lock()
	activeStep.name = "Microsoft Store WSL package installation"
	activeStep.since = time.Now()
	activeStep.mu.Unlock()
	installCtx, cancelInstall := context.WithTimeout(ctx, policy.wingetTimeout)
	launcher := i.wingetRun
	if launcher == nil {
		launcher = runWingetProcess
	}
	result := launcher(installCtx, path, args, logPath)
	installCtxErr := installCtx.Err()
	cancelInstall()
	activeStep.mu.Lock()
	activeStep.name = ""
	activeStep.mu.Unlock()
	elapsed := time.Since(record.StartedAt).Round(time.Second)
	i.printf("WinGet stage finished after %s\n", elapsed)
	if !result.started {
		record.Stage = "preflight-failed"
		record.Detail = "WinGet process did not start: " + fmt.Sprint(result.exitErr)
		record.UpdatedAt = time.Now().UTC()
		if err := writeWSLInstallRecord(record); err != nil {
			return fmt.Errorf("%w: WinGet did not start and the recovery record could not be updated: %v", ErrWSLUnknown, err)
		}
		guard = machineGuardForRecord(record, "preflight-failed")
		if err := writeMachineWSLGuard(i, guard); err != nil {
			return fmt.Errorf("%w: WinGet did not start, but machine recovery state could not be updated: %v; no fallback installer was started", ErrWSLUnknown, err)
		}
		return fallbackAfterNoStart(ctx, i, policy, targetSID, record.Detail)
	}
	record.Stage = "winget-running"
	record.PID = result.pid
	record.ProcessCreated = result.processCreated
	if !result.startedAt.IsZero() {
		record.UpdatedAt = result.startedAt.UTC()
	}
	if err := writeWSLInstallRecord(record); err != nil {
		record.Stage = "unknown"
		record.Detail = "WinGet started, but the process identity could not be persisted: " + err.Error()
		_ = writeWSLInstallRecord(record)
		guard = machineGuardForRecord(record, "unknown")
		_ = writeMachineWSLGuard(i, guard)
		return fmt.Errorf("%w: %s; no second WSL installer was started; see %s", ErrWSLUnknown, record.Detail, logPath)
	}
	guard = machineGuardForRecord(record, "winget-running")
	if err := writeMachineWSLGuard(i, guard); err != nil {
		return fmt.Errorf("%w: WinGet started but machine recovery state could not be updated: %v; no second installer was started. Log: %s", ErrWSLUnknown, err, logPath)
	}
	if !result.finished {
		record.Stage = "unknown"
		record.Canceled = errors.Is(ctx.Err(), context.Canceled)
		record.TimedOut = errors.Is(installCtxErr, context.DeadlineExceeded) && ctx.Err() == nil
		record.Detail = "WinGet was started but did not naturally exit; the Store deployment may still be active"
		if record.Canceled {
			record.Detail = "user canceled setup after WinGet started; the Store deployment may still be active"
		}
		if record.TimedOut {
			record.Detail = "WinGet wait timed out; its process was left running and the Store deployment may still be active"
		}
		record.UpdatedAt = time.Now().UTC()
		_ = captureWSLInstallRecheck(&record, i, targetSID, policy)
		_ = writeWSLInstallRecord(record)
		guard = machineGuardForRecord(record, "unknown")
		_ = writeMachineWSLGuard(i, guard)
		if record.Canceled {
			return fmt.Errorf("%w: %s; no second installer was started; rerun Setup after checking Store and WinGet status. Log: %s", context.Canceled, record.Detail, logPath)
		}
		return fmt.Errorf("%w: %s; no second installer was started. Check Store download status, review WinGet diagnostics, then rerun Setup. Log: %s", ErrWSLTimeout, record.Detail, logPath)
	}
	exitCode := result.exitCode
	record.ExitCode = &exitCode
	if ctx.Err() != nil || installCtxErr != nil {
		record.Stage = "unknown"
		record.Canceled = errors.Is(ctx.Err(), context.Canceled) || errors.Is(installCtxErr, context.Canceled)
		record.TimedOut = errors.Is(installCtxErr, context.DeadlineExceeded) && ctx.Err() == nil
		record.Detail = "WinGet exited while Setup cancellation or timeout was being reported; the package stage was not accepted"
		record.UpdatedAt = time.Now().UTC()
		_ = captureWSLInstallRecheck(&record, i, targetSID, policy)
		_ = writeWSLInstallRecord(record)
		guard = machineGuardForRecord(record, "unknown")
		_ = writeMachineWSLGuard(i, guard)
		if record.Canceled {
			return fmt.Errorf("%w: %s; no second installer was started; inspect Store and WinGet status before retrying. Log: %s", context.Canceled, record.Detail, logPath)
		}
		return fmt.Errorf("%w: %s; no second installer was started. Inspect Store and WinGet status before retrying. Log: %s", ErrWSLTimeout, record.Detail, logPath)
	}
	if result.exitErr != nil || result.exitCode != 0 {
		record.Stage = "unknown"
		record.Detail = fmt.Sprintf("WinGet naturally exited with code %d; package completion and deployment terminal state are not proven", result.exitCode)
		record.UpdatedAt = time.Now().UTC()
		_ = captureWSLInstallRecheck(&record, i, targetSID, policy)
		_ = writeWSLInstallRecord(record)
		guard = machineGuardForRecord(record, "unknown")
		_ = writeMachineWSLGuard(i, guard)
		return fmt.Errorf("%w: %s; no automatic fallback is safe without proof that the Store deployment stopped. Review Store status and %s, then rerun Setup after WSL is usable", ErrWSLUnknown, record.Detail, logPath)
	}

	i.printf("Verifying Microsoft WSL package registration and WSL CLI state\n")
	packageState, packageErr := queryWSLAppxState(ctx, i, targetSID)
	probe := probeWSLRuntime(ctx, i)
	featureStates, featureErr := queryWSLFeatureStates(ctx, i, policy)
	if packageErr != nil || !packageState.healthy || featureErr != nil || (!probe.ready && !hasPendingWSLFeature(featureStates) && !featureNeedsEnable(featureStates["VirtualMachinePlatform"])) {
		record.Stage = "unknown"
		record.Detail = "WinGet exited 0, but the post-install package, CLI, or component checks did not match an accepted install stage"
		if packageErr != nil {
			record.PackageRecheck = "query error: " + packageErr.Error()
		} else {
			record.PackageRecheck = packageState.detail
		}
		if featureErr != nil {
			record.RuntimeRecheck = "Windows component query error: " + featureErr.Error()
		} else if probe.ready {
			record.RuntimeRecheck = "WSL CLI ready"
		} else {
			record.RuntimeRecheck = "WSL CLI unavailable; required feature state did not explain the stage"
		}
		record.UpdatedAt = time.Now().UTC()
		_ = writeWSLInstallRecord(record)
		guard = machineGuardForRecord(record, "unknown")
		_ = writeMachineWSLGuard(i, guard)
		return fmt.Errorf("%w: %s; no official installer was started because WinGet had already started. Review Store and WinGet status, then retry after resolving the conflict. Log: %s", ErrWSLUnknown, record.Detail, logPath)
	}
	record.Stage = "package-installed"
	record.PackageRecheck = packageState.detail
	if probe.ready {
		record.RuntimeRecheck = "WSL CLI is available"
	} else {
		record.RuntimeRecheck = "WSL CLI is waiting for a Windows component or restart"
	}
	record.Detail = fmt.Sprintf("WinGet naturally exited 0; official package identity and target-user registration are healthy; elapsed %s", elapsed)
	record.UpdatedAt = time.Now().UTC()
	if err := writeWSLInstallRecord(record); err != nil {
		return fmt.Errorf("%w: WSL package checks passed, but success state could not be persisted: %v; see %s", ErrWSLUnknown, err, logPath)
	}
	guard = machineGuardForRecord(record, "package-installed")
	if err := writeMachineWSLGuard(i, guard); err != nil {
		return fmt.Errorf("%w: WSL package checks passed, but machine success state could not be persisted: %v; see %s", ErrWSLUnknown, err, logPath)
	}
	return finishStoreWSLStage(ctx, i, policy, targetSID, &record, true)
}

func finishStoreWSLStage(ctx context.Context, i *installer, policy wslPolicy, targetSID string, record *wslInstallRecord, persist bool) error {
	packageState, err := queryWSLAppxState(ctx, i, targetSID)
	if err != nil || !packageState.healthy {
		if err == nil {
			err = errors.New(packageState.detail)
		}
		return fmt.Errorf("%w: official WSL package is not healthy for the target user: %v", ErrWSLUnknown, err)
	}
	probe := probeWSLRuntime(ctx, i)
	states, err := queryWSLFeatureStates(ctx, i, policy)
	if err != nil {
		return fmt.Errorf("%w: official WSL package is healthy but Windows component state is unknown: %v", ErrWSLUnknown, err)
	}
	if persist && record != nil {
		record.Stage = "package-installed"
		record.PackageRecheck = packageState.detail
		record.RuntimeRecheck = "WSL CLI ready"
		record.UpdatedAt = time.Now().UTC()
	}
	if hasPendingWSLFeature(states) {
		if persist && record != nil {
			record.RuntimeRecheck = "a WSL Windows feature is pending restart"
			_ = writeWSLInstallRecord(*record)
		}
		return fmt.Errorf("%w: Microsoft Store WSL package is installed; a Windows component is pending. Restart Windows and run Setup again", ErrRebootRequired)
	}
	if featureNeedsEnable(states["VirtualMachinePlatform"]) {
		if persist && record != nil {
			record.RuntimeRecheck = "VirtualMachinePlatform is disabled"
			_ = writeWSLInstallRecord(*record)
		}
		return prepareVMPForWSL2(ctx, i, policy)
	}
	if !probe.ready {
		if persist && record != nil {
			record.RuntimeRecheck = "package healthy; WSL CLI unavailable while required component reports enabled"
			record.Detail = "WinGet package verification passed, but WSL CLI remains unavailable"
			record.UpdatedAt = time.Now().UTC()
			_ = writeWSLInstallRecord(*record)
		}
		return fmt.Errorf("%w: official WSL package is healthy and VirtualMachinePlatform is enabled, but WSL CLI is not available; no second installer was started", ErrWSLUnknown)
	}
	if persist && record != nil {
		if err := writeWSLInstallRecord(*record); err != nil {
			return fmt.Errorf("%w: could not persist the verified WSL package state: %v", ErrWSLUnknown, err)
		}
	}
	i.printf("Microsoft Store WSL package and CLI checks passed; continuing to Ubuntu preparation\n")
	return nil
}

func fallbackBeforeWinget(ctx context.Context, i *installer, policy wslPolicy, targetSID, reason string) error {
	i.printf("WinGet was not started: %s\n", reason)
	return persistSafePreflightFailure(ctx, i, policy, targetSID, reason)
}

func fallbackAfterNoStart(ctx context.Context, i *installer, policy wslPolicy, targetSID, reason string) error {
	i.printf("WinGet could not start; rechecking WSL state before the existing WSL compatibility path\n")
	return persistSafePreflightFailure(ctx, i, policy, targetSID, reason)
}

func persistSafePreflightFailure(ctx context.Context, i *installer, policy wslPolicy, targetSID, reason string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	record, err := newWSLInstallRecord(targetSID, "preflight-failed")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrWSLUnknown, err)
	}
	record.Detail = reason
	if err := writeWSLInstallRecord(record); err != nil {
		return fmt.Errorf("%w: WinGet was not started but the recovery state could not be persisted: %v; no official installer was started", ErrWSLUnknown, err)
	}
	if err := writeMachineWSLGuard(i, machineGuardForRecord(record, "preflight-failed")); err != nil {
		return fmt.Errorf("%w: WinGet was not started but machine recovery state could not be persisted: %v; no official installer was started", ErrWSLUnknown, err)
	}
	probe := probeWSLRuntime(ctx, i)
	if probe.ready {
		return prepareVMPForWSL2(ctx, i, policy)
	}
	state, err := queryWSLAppxState(ctx, i, targetSID)
	if err != nil {
		return fmt.Errorf("%w: WSL package could not be rechecked before fallback: %v", ErrWSLUnknown, err)
	}
	if state.present {
		if state.healthy {
			return finishStoreWSLStage(ctx, i, policy, targetSID, &record, false)
		}
		return fmt.Errorf("%w: WSL package state changed before fallback: %s", ErrWSLUnknown, state.detail)
	}
	i.printf("The recheck found no runtime or Store package change; entering the existing WSL compatibility path\n")
	return ensureWSLOfficial(ctx, i, policy)
}

func reportUnknownWSLAttempt(ctx context.Context, i *installer, policy wslPolicy, record *wslInstallRecord, reason string) error {
	detail := reason
	if record != nil {
		activity, activityErr := processActivityFor(i, record.PID, record.ProcessCreated)
		if activity == processActivityActive {
			detail = "the previous WinGet process is still active; " + reason
		} else if record.PID > 0 && record.ProcessCreated > 0 && (activity == processActivityUnknown || activityErr != nil) {
			detail = fmt.Sprintf("the previous WinGet process state cannot be verified (%v); %s", activityErr, reason)
		} else if record.Stage == "winget-prepared" {
			detail = "the previous setup stopped after durable WinGet preflight but before its process identity was recorded; process start and Store deployment state are unknown; " + reason
		} else {
			detail = "the previous WinGet process is not proven active, but AppX deployment completion is unknown; " + reason
		}
		_ = captureWSLInstallRecheck(record, i, record.TargetSID, policy)
		record.Stage = "unknown"
		record.Detail = detail
		record.UpdatedAt = time.Now().UTC()
		_ = writeWSLInstallRecord(*record)
		_ = writeMachineWSLGuard(i, machineGuardForRecord(*record, "unknown"))
	}
	return fmt.Errorf("%w: %s. Do not start a second installer. Check Settings > Apps > Installed apps for Windows Subsystem for Linux, inspect Store downloads and Task Manager for winget.exe, then run `wsl.exe --status` and `wsl.exe --list --quiet`. Rerun Setup only after the WSL CLI works or the pending Windows feature has been restarted. Review %s when present", ErrWSLUnknown, detail, func() string {
		if record != nil && record.LogPath != "" {
			return record.LogPath
		}
		return "the Setup log"
	}())
}

func captureWSLInstallRecheck(record *wslInstallRecord, i *installer, targetSID string, policy wslPolicy) error {
	ctx, cancel := context.WithTimeout(context.Background(), policy.commandTimeout)
	defer cancel()
	probe := probeWSLRuntime(ctx, i)
	if probe.ready {
		record.RuntimeRecheck = "WSL CLI ready; a later Setup run can reuse it"
	} else {
		record.RuntimeRecheck = "WSL CLI unavailable"
	}
	state, err := queryWSLAppxState(ctx, i, targetSID)
	if err != nil {
		record.PackageRecheck = "query error: " + err.Error()
		return err
	}
	if state.present {
		record.PackageRecheck = state.detail
	} else {
		record.PackageRecheck = "official Store package is not registered for the target user"
	}
	return nil
}

func ensureWSLOfficial(ctx context.Context, i *installer, policy wslPolicy) error {
	return ensureWSLOfficialWithState(ctx, i, policy, nil, nil)
}

func ensureWSLOfficialWithState(ctx context.Context, i *installer, policy wslPolicy, featureStates map[string]wslFeatureState, featureErr error) error {
	options, helpErr := queryWSLInstallOptions(ctx, i, policy.commandTimeout)
	return ensureWSLOfficialWithOptions(ctx, i, policy, options, helpErr, featureStates, featureErr)
}

func ensureWSLOfficialWithOptions(ctx context.Context, i *installer, policy wslPolicy, options wslInstallOptions, helpErr error, featureStates map[string]wslFeatureState, featureErr error) error {
	i.printf("Checking the official WSL CLI compatibility path\n")
	if helpErr != nil {
		if errors.Is(helpErr, context.Canceled) {
			return helpErr
		}
		if errors.Is(helpErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: wsl --help capability probe timed out; no WSL installation command was started. See setup.log for details", ErrWSLTimeout)
		}
		return fmt.Errorf("%w: could not verify WSL CLI options from wsl --help: %s; no WSL installation command was started. See setup.log for details", ErrWSLUnknown, describeCommand("wsl --help", helpErr, nil))
	}
	if !options.install {
		return fmt.Errorf("%w: wsl --help does not advertise --install; no WSL installation command was started. See setup.log for details", ErrWSLUnsupported)
	}
	if featureStates == nil && featureErr == nil {
		featureStates, featureErr = queryWSLFeatureStates(ctx, i, policy)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if featureErr != nil {
		i.printf("Windows optional feature state is unknown; automatic DISM changes will be skipped unless a later read-only query succeeds\n")
	} else if hasPendingWSLFeature(featureStates) {
		return fmt.Errorf("%w: a WSL Windows feature is pending; restart Windows and run Setup again", ErrRebootRequired)
	}
	if !options.noDistribution {
		return runOfficialWSLPath(i, func() error {
			return ensureLegacyWSL(ctx, options, featureStates, featureErr, i, policy)
		})
	}
	return runOfficialWSLPath(i, func() error {
		return runModernOfficialWSLPath(ctx, i, policy, options)
	})
}

func runModernOfficialWSLPath(ctx context.Context, i *installer, policy wslPolicy, options wslInstallOptions) error {
	defaultAttempt := runWSLInstallAttempt(ctx, i, policy, "--install", "--no-distribution")
	if defaultAttempt.ready {
		return prepareVMPForWSL2(ctx, i, policy)
	}
	if err := defaultAttempt.blockingError(ctx); err != nil {
		return stopWSLAfterBlock(err, "default WSL online installation", defaultAttempt.summary(), "not attempted")
	}
	if states, err := queryWSLFeatureStates(ctx, i, policy); err == nil && hasPendingWSLFeature(states) {
		return fmt.Errorf("%w: a WSL Windows feature became pending during the default install; restart Windows and run Setup again", ErrRebootRequired)
	}
	if !options.webDownload {
		return finishWSLInstallFailure(ctx, i, policy, defaultAttempt, nil)
	}
	webAttempt := runWSLInstallAttempt(ctx, i, policy, "--install", "--web-download", "--no-distribution")
	if webAttempt.ready {
		return prepareVMPForWSL2(ctx, i, policy)
	}
	if err := webAttempt.blockingError(ctx); err != nil {
		return stopWSLAfterBlock(err, "WSL web-download fallback", defaultAttempt.summary(), webAttempt.summary())
	}
	return finishWSLInstallFailure(ctx, i, policy, defaultAttempt, &webAttempt)
}

type wingetInstallFlags struct {
	noUpgrade bool
}

const trustedWingetScript = `$ErrorActionPreference = 'Stop'
$packages = @(Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' -ErrorAction Stop)
if ($packages.Count -ne 1) { throw 'App Installer package is missing or ambiguous for the current user' }
$p = $packages[0]
$exe = Join-Path $p.InstallLocation 'winget.exe'
$sig = Get-AuthenticodeSignature -LiteralPath $exe
[pscustomobject]@{
  name = $p.Name
  packageFamilyName = $p.PackageFamilyName
  publisher = $p.Publisher
  installLocation = $p.InstallLocation
  executable = $exe
  signatureStatus = $sig.Status.ToString()
  signerSubject = if ($null -eq $sig.SignerCertificate) { '' } else { $sig.SignerCertificate.Subject }
} | ConvertTo-Json -Compress`

const wslAppxQueryScript = `$ErrorActionPreference = 'Stop'
$targetSid = '__TARGET_SID__'
$packages = @(Get-AppxPackage -User $targetSid -Name 'MicrosoftCorporationII.WindowsSubsystemForLinux' -ErrorAction Stop)
$result = @()
foreach ($p in $packages) {
  $userInfoProperty = $p.PSObject.Properties['PackageUserInformation']
  $userInfoPresent = $null -ne $userInfoProperty
  $userInfo = @()
  if ($userInfoPresent -and $null -ne $userInfoProperty.Value) {
    foreach ($u in @($userInfoProperty.Value)) {
      $userSid = if ($null -ne $u.UserSecurityId) { [string]$u.UserSecurityId.Value } else { '' }
      $installState = if ($null -ne $u.InstallState) { $u.InstallState.ToString() } else { '' }
      $userInfo += [pscustomobject]@{ userSID = $userSid; installState = $installState }
    }
  }
  $result += [pscustomobject]@{
    name = $p.Name
    packageFamilyName = $p.PackageFamilyName
    publisher = $p.Publisher
    status = $p.Status.ToString()
    targetSID = $targetSid
    registrationSource = 'Get-AppxPackage -User'
    packageUserInformationPresent = [bool]$userInfoPresent
    packageUserInformation = @($userInfo)
  }
}
ConvertTo-Json -InputObject @($result) -Compress -Depth 4`

func discoverTrustedWinget(ctx context.Context, i *installer) (string, error) {
	output, err := i.runDiagOutput(ctx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", trustedWingetScript)
	if err != nil {
		return "", fmt.Errorf("could not inspect the current user's Microsoft App Installer package: %w", err)
	}
	var entry wingetEntry
	if err := json.Unmarshal(output, &entry); err != nil {
		return "", fmt.Errorf("could not parse the trusted WinGet registration: %w", err)
	}
	if entry.Name != wingetInstallerPackageName || entry.PackageFamilyName != wingetInstallerFamily {
		return "", fmt.Errorf("current user's App Installer identity is not the official Microsoft package")
	}
	if !strings.HasPrefix(strings.ToUpper(entry.Publisher), "CN=MICROSOFT CORPORATION") {
		return "", fmt.Errorf("current user's App Installer publisher is not Microsoft")
	}
	if !strings.EqualFold(entry.SignatureStatus, "Valid") || !strings.HasPrefix(strings.ToUpper(entry.SignerSubject), "CN=MICROSOFT CORPORATION") {
		return "", fmt.Errorf("winget.exe does not have a valid Microsoft Authenticode signature")
	}
	root, err := filepath.Abs(entry.InstallLocation)
	if err != nil {
		return "", fmt.Errorf("invalid App Installer location: %w", err)
	}
	exe, err := filepath.Abs(entry.Executable)
	if err != nil {
		return "", fmt.Errorf("invalid WinGet executable path: %w", err)
	}
	expected := filepath.Join(root, "winget.exe")
	if !strings.EqualFold(filepath.Clean(exe), filepath.Clean(expected)) {
		return "", fmt.Errorf("WinGet executable is outside the registered App Installer package")
	}
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("registered winget.exe is missing or not a regular file")
	}
	return exe, nil
}

func inspectWingetFlags(ctx context.Context, i *installer, path string) (wingetInstallFlags, error) {
	output, err := i.runDiagOutput(ctx, path, "install", "--help")
	if err != nil {
		return wingetInstallFlags{}, fmt.Errorf("winget install --help failed: %w", err)
	}
	return parseWingetInstallFlags(output)
}

func parseWingetInstallFlags(output []byte) (wingetInstallFlags, error) {
	for _, option := range []string{"--id", "--exact", "--source", "--silent", "--accept-source-agreements", "--accept-package-agreements", "--disable-interactivity", "--verbose-logs"} {
		if !helpSupportsOption(output, option) {
			return wingetInstallFlags{}, fmt.Errorf("the installed WinGet version does not advertise required option %s", option)
		}
	}
	return wingetInstallFlags{noUpgrade: helpSupportsOption(output, "--no-upgrade")}, nil
}

func helpSupportsOption(output []byte, option string) bool {
	for _, field := range strings.Fields(string(normalizeDiagnostic(output))) {
		for _, token := range strings.Split(field, ",") {
			token = strings.Trim(token, "`'\"()[]{}:;.")
			if value, _, _ := strings.Cut(token, "="); value == option {
				return true
			}
		}
	}
	return false
}

func queryWSLAppxState(ctx context.Context, i *installer, targetSID string) (wslAppxState, error) {
	if targetSID == "" || strings.ContainsAny(targetSID, "'\r\n\x00") {
		return wslAppxState{}, errors.New("invalid target user SID")
	}
	script := strings.Replace(wslAppxQueryScript, "__TARGET_SID__", targetSID, 1)
	output, err := i.runDiagOutput(ctx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil {
		return wslAppxState{}, fmt.Errorf("query the official WSL package for target SID %s with Get-AppxPackage -User: %w", targetSID, err)
	}
	var entries []wslAppxEntry
	if err := json.Unmarshal(output, &entries); err != nil {
		return wslAppxState{}, fmt.Errorf("parse the official WSL package registration for target SID %s: %w", targetSID, err)
	}
	if len(entries) == 0 {
		return wslAppxState{detail: fmt.Sprintf("Get-AppxPackage -User %s returned no official WSL package", targetSID)}, nil
	}
	if len(entries) != 1 {
		return wslAppxState{present: true, detail: fmt.Sprintf("Get-AppxPackage -User %s returned %d official WSL package registrations", targetSID, len(entries))}, nil
	}
	return assessWSLAppxEntry(entries[0], targetSID), nil
}

func assessWSLAppxEntry(entry wslAppxEntry, targetSID string) wslAppxState {
	evidence := fmt.Sprintf("Get-AppxPackage -User %s", targetSID)
	state := wslAppxState{present: true}
	switch {
	case entry.Name != wslStorePackageName:
		state.detail = evidence + ": package name does not match the official Store identity"
	case entry.PackageFamilyName != wslStorePackageFamily:
		state.detail = evidence + ": package family does not match the official Store identity"
	case !strings.HasPrefix(strings.ToUpper(entry.Publisher), "CN=MICROSOFT CORPORATION"):
		state.detail = evidence + ": package publisher is not Microsoft"
	case !strings.EqualFold(entry.Status, "Ok"):
		state.detail = evidence + ": package status is " + entry.Status
	case !strings.EqualFold(entry.TargetSID, targetSID):
		state.detail = evidence + ": result target SID does not match the requested SID"
	case entry.RegistrationSource != "Get-AppxPackage -User":
		state.detail = evidence + ": registration source does not match the required target-user query"
	default:
		if conflict := appxUserInformationConflict(entry, targetSID); conflict != "" {
			state.detail = evidence + ": " + conflict
			break
		}
		state.healthy = true
		if !entry.PackageUserInformationPresent {
			state.detail = evidence + " returned the official package with Status=Ok; PackageUserInformation was not reported and no contradictory state was found"
		} else if len(entry.PackageUserInformation) == 0 {
			state.detail = evidence + " returned the official package with Status=Ok; PackageUserInformation was empty and no contradictory state was found"
		} else {
			state.detail = evidence + " returned the official package with Status=Ok; PackageUserInformation contains a matching Installed entry"
		}
	}
	return state
}

func appxUserInformationConflict(entry wslAppxEntry, targetSID string) string {
	if len(entry.PackageUserInformation) == 0 {
		return ""
	}
	if !entry.PackageUserInformationPresent {
		return "PackageUserInformation entries were returned but the property was marked unavailable"
	}
	var targetEntries []wslAppxUserInfo
	for _, user := range entry.PackageUserInformation {
		if strings.EqualFold(user.UserSID, targetSID) {
			targetEntries = append(targetEntries, user)
		}
	}
	switch {
	case len(targetEntries) == 0:
		return "PackageUserInformation lists registrations but none match the queried target SID"
	case len(targetEntries) != 1:
		return "PackageUserInformation contains multiple entries for the queried target SID"
	case !strings.EqualFold(targetEntries[0].InstallState, "Installed"):
		return "PackageUserInformation explicitly reports target InstallState=" + targetEntries[0].InstallState
	default:
		return ""
	}
}
func wingetInstallArgs(flags wingetInstallFlags) []string {
	args := []string{
		"install", "--id", wslStoreProductID, "--exact", "--source", "msstore",
		"--silent", "--accept-source-agreements", "--accept-package-agreements",
		"--disable-interactivity", "--verbose-logs",
	}
	if flags.noUpgrade {
		args = append(args, "--no-upgrade")
	}
	return args
}

func newWingetRunLogPath(runID string) (string, error) {
	dir := WindowsStatePath("logs")
	if dir == "" {
		return "", errors.New("LOCALAPPDATA is not set; cannot persist the WinGet diagnostic log")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create WinGet log directory: %w", err)
	}
	path := filepath.Join(dir, "wsl-store-"+runID+".log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create unique WinGet log: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func runWingetProcess(ctx context.Context, path string, args []string, logPath string) childProcessResult {
	result := childProcessResult{}
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		result.exitErr = fmt.Errorf("open WinGet log: %w", err)
		return result
	}
	sink := &wingetLogSink{file: logFile}
	stdout := &redactingWingetWriter{sink: sink}
	stderr := &redactingWingetWriter{sink: sink}
	cmd := exec.Command(path, args...)
	hideConsole(cmd)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		result.exitErr = err
		return result
	}
	result.started = true
	result.pid = cmd.Process.Pid
	result.startedAt = time.Now()
	result.processCreated = processCreatedTime(cmd.Process.Pid)
	waited := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		stdout.finish()
		stderr.finish()
		_ = logFile.Sync()
		_ = logFile.Close()
		waited <- waitErr
	}()
	select {
	case err := <-waited:
		result.finished = true
		result.exitErr = err
	case <-ctx.Done():
		select {
		case err := <-waited:
			result.finished = true
			result.exitErr = err
		default:
			result.exitCode = -1
			return result
		}
	}
	if cmd.ProcessState != nil {
		result.exitCode = cmd.ProcessState.ExitCode()
	}
	return result
}

const maxWingetDiagnosticLine = 64 << 10

type wingetLogSink struct {
	mu   sync.Mutex
	file *os.File
}

type redactingWingetWriter struct {
	sink    *wingetLogSink
	line    []byte
	discard bool
	utf16   bool
}

func (w *redactingWingetWriter) Write(p []byte) (int, error) {
	inputLen := len(p)
	for len(p) > 0 {
		pending := append(w.line[:0], w.line...)
		pending = append(pending, p...)
		w.line = nil
		w.utf16 = w.utf16 || looksLikeUTF16LE(pending)
		breakAt, breakSize := diagnosticLineBreak(pending, w.utf16)
		if breakAt < 0 {
			if w.discard {
				if w.utf16 && len(pending) > 0 && pending[len(pending)-1] == '\n' {
					w.line = []byte{'\n'}
				}
				return inputLen, nil
			}
			if len(pending) > maxWingetDiagnosticLine {
				w.discard = true
				if w.utf16 && len(pending) > 0 && pending[len(pending)-1] == '\n' {
					w.line = []byte{'\n'}
				}
				return inputLen, nil
			}
			w.line = pending
			return inputLen, nil
		}
		lineEnd := breakAt + breakSize
		if w.discard || lineEnd > maxWingetDiagnosticLine {
			if err := w.writeLine([]byte("[diagnostic line omitted: exceeds limit]\n")); err != nil {
				return inputLen, err
			}
		} else if err := w.writeLine(pending[:lineEnd]); err != nil {
			return inputLen, err
		}
		w.discard = false
		w.utf16 = false
		p = pending[lineEnd:]
	}
	return inputLen, nil
}

func looksLikeUTF16LE(data []byte) bool {
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xfe {
		return true
	}
	limit := len(data)
	if limit > 64 {
		limit = 64
	}
	oddNUL, evenNUL := 0, 0
	for index := 0; index < limit; index++ {
		if data[index] == 0 {
			if index%2 == 0 {
				evenNUL++
			} else {
				oddNUL++
			}
		}
	}
	return oddNUL >= 2 && oddNUL > evenNUL
}

func diagnosticLineBreak(data []byte, utf16 bool) (int, int) {
	if utf16 {
		for index := 0; index+1 < len(data); index += 2 {
			if data[index] == '\n' && data[index+1] == 0 {
				return index, 2
			}
		}
		return -1, 0
	}
	index := bytes.IndexByte(data, '\n')
	if index < 0 {
		return -1, 0
	}
	return index, 1
}

func (w *redactingWingetWriter) writeLine(line []byte) error {
	if len(line) == 0 {
		return nil
	}
	clean := redactDiagnostic(normalizeDiagnostic(line))
	w.sink.mu.Lock()
	defer w.sink.mu.Unlock()
	_, err := w.sink.file.Write(clean)
	return err
}

func (w *redactingWingetWriter) finish() {
	if w.discard {
		_ = w.writeLine([]byte("[diagnostic line omitted: exceeds limit]\n"))
	} else if len(w.line) > 0 {
		_ = w.writeLine(w.line)
	}
	w.line = nil
}

func processCreatedTime(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	process, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(process)
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return 0
	}
	return created.Nanoseconds()
}

const (
	waitObject0                                = 0x00000000
	waitFailed                                 = 0xffffffff
	waitTimeout                                = 0x00000102
	windowsErrorInvalidParameter syscall.Errno = 87
)

var waitForSingleObjectProcess = syscall.NewLazyDLL("kernel32.dll").NewProc("WaitForSingleObject")

func inspectProcessInstanceActivity(pid int, createdAt int64) (processActivityState, error) {
	if pid <= 0 || createdAt <= 0 {
		return processActivityUnknown, errors.New("process ID or creation timestamp is missing")
	}
	process, err := syscall.OpenProcess(processQueryLimitedInformation|syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		state, classifyErr := classifyProcessOpenError(err)
		if classifyErr != nil {
			return state, fmt.Errorf("open process %d: %w", pid, classifyErr)
		}
		return state, nil
	}
	defer syscall.CloseHandle(process)
	var created, exited, kernel, user syscall.Filetime
	timeErr := syscall.GetProcessTimes(process, &created, &exited, &kernel, &user)
	result, _, callErr := waitForSingleObjectProcess.Call(uintptr(process), 0)
	var waitErr error
	if result == waitFailed {
		if callErr == nil || callErr == syscall.Errno(0) {
			callErr = errors.New("WaitForSingleObject returned WAIT_FAILED without an error code")
		}
		waitErr = callErr
	}
	state, observationErr := classifyProcessObservation(createdAt, created.Nanoseconds(), result, timeErr, waitErr)
	if observationErr != nil {
		return state, fmt.Errorf("process %d activity query: %w", pid, observationErr)
	}
	return state, nil
}

func classifyProcessOpenError(err error) (processActivityState, error) {
	if errors.Is(err, windowsErrorInvalidParameter) {
		return processActivityInactive, nil
	}
	return processActivityUnknown, err
}

func classifyProcessObservation(expectedCreated, actualCreated int64, waitResult uintptr, timeErr, waitErr error) (processActivityState, error) {
	if timeErr != nil {
		return processActivityUnknown, fmt.Errorf("query process creation time: %w", timeErr)
	}
	if expectedCreated <= 0 || actualCreated <= 0 {
		return processActivityUnknown, errors.New("process creation timestamp is unavailable")
	}
	if expectedCreated != actualCreated {
		return processActivityInactive, nil
	}
	if waitErr != nil {
		return processActivityUnknown, waitErr
	}
	switch waitResult {
	case waitTimeout:
		return processActivityActive, nil
	case waitObject0:
		return processActivityInactive, nil
	default:
		return processActivityUnknown, fmt.Errorf("WaitForSingleObject returned unexpected status 0x%x", waitResult)
	}
}
