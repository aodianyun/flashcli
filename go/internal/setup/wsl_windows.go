//go:build windows

package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	ErrWSLPermission    = errors.New("WSL installation requires administrator permissions")
	ErrWSLUnsupported   = errors.New("this Windows or WSL CLI version is not supported by automatic setup")
	ErrWSLTimeout       = errors.New("WSL installation timed out")
	ErrWSLUnknown       = errors.New("WSL runtime state could not be determined")
	ErrWSLInstallFailed = errors.New("WSL runtime installation did not complete")
)

type wslPolicy struct {
	commandTimeout        time.Duration
	componentQueryTimeout time.Duration
	componentQueryRetries int
	installTimeout        time.Duration
	wingetTimeout         time.Duration
	verifyTimeout         time.Duration
	pollInterval          time.Duration
	featureTimeout        time.Duration
}

var defaultWSLPolicy = wslPolicy{
	commandTimeout:        10 * time.Second,
	componentQueryTimeout: 30 * time.Second,
	componentQueryRetries: 1,
	installTimeout:        20 * time.Minute,
	wingetTimeout:         30 * time.Minute,
	verifyTimeout:         60 * time.Second,
	pollInterval:          3 * time.Second,
	featureTimeout:        5 * time.Minute,
}

type wslProbeResult struct {
	ready        bool
	statusErr    error
	listErr      error
	statusOutput []byte
	listOutput   []byte
}

type wslFeatureState uint8

const (
	wslFeatureUnknown wslFeatureState = iota
	wslFeatureEnabled
	wslFeatureDisabled
	wslFeatureDisabledWithPayloadRemoved
	wslFeatureEnablePending
	wslFeatureDisablePending
	wslFeatureInstallPending
	wslFeatureUninstallPending
	wslFeatureNotPresent
	wslFeatureRemoved
	wslFeatureStaged
)

var wslFeatures = []string{
	"Microsoft-Windows-Subsystem-Linux",
	"VirtualMachinePlatform",
}

var getSystemDirectoryProc = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

func trustedSystemExe(name string) (string, error) {
	if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("invalid Windows system executable name %q", name)
	}
	buffer := make([]uint16, 32768)
	length, _, callErr := getSystemDirectoryProc.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 {
		return "", fmt.Errorf("GetSystemDirectoryW failed: %w", callErr)
	}
	if length >= uintptr(len(buffer)) {
		return "", fmt.Errorf("GetSystemDirectoryW returned an oversized system directory")
	}
	path := filepath.Join(syscall.UTF16ToString(buffer[:length]), name)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("locate Windows system executable %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("Windows system executable %s is not a regular file", name)
	}
	return path, nil
}

func detectWSLAvailable(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return probeWSLRuntime(probeCtx, &installer{}).ready
}

func wslStatusOK(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return probeWSLRuntime(probeCtx, &installer{}).ready
}

func probeWSLRuntime(ctx context.Context, i *installer) wslProbeResult {
	return probeWSLRuntimeWithLogging(ctx, i, true)
}

func probeWSLRuntimeWithLogging(ctx context.Context, i *installer, logOutput bool) wslProbeResult {
	run := i.runDiagOutput
	if !logOutput {
		run = i.runDiagOutputQuiet
	}
	statusCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	statusOutput, statusErr := run(statusCtx, sysExe("wsl.exe"), "--status")
	cancel()
	if statusErr == nil {
		return wslProbeResult{ready: true, statusOutput: statusOutput}
	}

	// `--list --quiet` also succeeds on a usable runtime with no registered
	// distributions. No Ubuntu distribution is required to reuse WSL itself.
	listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	listOutput, listErr := run(listCtx, sysExe("wsl.exe"), "--list", "--quiet")
	cancel()
	return wslProbeResult{ready: listErr == nil, statusErr: statusErr, listErr: listErr, statusOutput: statusOutput, listOutput: listOutput}
}

func ensureWSL(ctx context.Context, opts Options, i *installer) error {
	return ensureWSLWithPolicy(ctx, opts, i, defaultWSLPolicy)
}

func ensureWSLWithPolicy(ctx context.Context, opts Options, i *installer, policy wslPolicy) error {
	if i.env.OS != "" && i.env.OS != "windows" {
		return fmt.Errorf("%w: WSL setup requires Windows", ErrWSLUnsupported)
	}
	if i.env.Arch != "" && i.env.Arch != "amd64" {
		return fmt.Errorf("%w: the Windows installer supports amd64, detected %s", ErrWSLUnsupported, i.env.Arch)
	}
	if opts.DryRun {
		i.printf("Read-only WSL channel plan: verify the current user, existing WSL runtime, installed package, and setup history\n")
		i.printf("Candidate Store command after trusted WinGet identity and parameter checks: winget install --id %s --exact --source msstore --silent --accept-source-agreements --accept-package-agreements --disable-interactivity --verbose-logs [--no-upgrade when supported]\n", wslStoreProductID)
		i.printf("If WinGet cannot start, recheck system state before entering the existing WSL compatibility path\n")
		return nil
	}

	targetSID, err := validateWSLTargetIdentity(i)
	if err != nil {
		return err
	}
	i.targetSID = targetSID
	probe := probeWSLRuntime(ctx, i)
	if err := checkMachineWSLHistory(ctx, opts, i, policy, targetSID, probe); err != nil {
		return err
	}
	if err := checkPendingWSLImportRecord(ctx, opts, i); err != nil {
		return err
	}
	record, hasRecord, recordErr := readWSLInstallRecord()
	if recordErr == nil && hasRecord && !strings.EqualFold(record.TargetSID, targetSID) {
		return fmt.Errorf("%w: the previous WSL install record belongs to SID %s, current target SID is %s", ErrWSLUnknown, record.TargetSID, targetSID)
	}
	if recordErr == nil && hasRecord && wslRecordNeedsRecovery(record.Stage) {
		if err := checkPerUserWSLHistory(ctx, i, policy, targetSID, &record, probe); err != nil {
			return err
		}
	}
	if probe.ready {
		if recordErr != nil {
			i.printf("WSL runtime is usable; the recovery record could not be read and will be preserved: %v\n", recordErr)
		}
		i.printf("WSL runtime is available; reusing it without installing or upgrading the WSL package\n")
		if opts.Distro != "" && distroMarkerOwns(opts.Distro) {
			if reused, err := checkExistingProductDistro(ctx, opts, i); err != nil {
				if errors.Is(err, errWSLGuestProbe) {
					return recoverOwnedWSLGuest(ctx, opts, i, policy, err)
				}
				return err
			} else if reused {
				i.printf("Verified WSL2 Guest is usable; skipping optional feature queries\n")
				return nil
			}
		}
		return prepareVMPForWSL2(ctx, i, policy)
	}
	i.printf("WSL runtime is not confirmed ready; checking the current user's installed WSL package and install history\n")
	if recordErr != nil {
		return fmt.Errorf("%w: %v; inspect the recovery record and WSL state before retrying", ErrWSLUnknown, recordErr)
	}
	packageState, packageErr := queryWSLAppxState(ctx, i, targetSID)
	if packageErr != nil {
		return fmt.Errorf("%w: could not verify the current user's WSL package state: %v; no installer was started", ErrWSLUnknown, packageErr)
	}
	if packageState.present && !packageState.healthy {
		return fmt.Errorf("%w: %s; no second installer was started", ErrWSLUnknown, packageState.detail)
	}
	if hasRecord && record.Stage == "package-installed" && !packageState.healthy {
		return fmt.Errorf("%w: the previous WinGet run recorded package installation, but the official package is no longer registered; no installer was started", ErrWSLUnknown)
	}
	if packageState.healthy {
		i.printf("Official Microsoft WSL package is already registered; WinGet will not be run again\n")
		return finishStoreWSLStage(ctx, i, policy, targetSID, &record, hasRecord)
	}
	featureStates, featureErr := queryWSLFeatureStates(ctx, i, policy)
	if err := ctx.Err(); err != nil {
		return err
	}
	if featureErr != nil {
		return fmt.Errorf("%w: WSL package is absent but Windows optional feature state could not be verified: %v; no installer was started", ErrWSLUnknown, featureErr)
	}
	if hasPendingWSLFeature(featureStates) {
		return fmt.Errorf("%w: a WSL Windows feature is pending; restart Windows and run Setup again", ErrRebootRequired)
	}
	i.printf("No usable WSL runtime or registered Store package was found; checking WinGet before the WSL compatibility path\n")
	// WSL help capabilities constrain only the compatibility path. They do
	// not determine whether the independently verified Store route is usable.
	return installWSLFromStore(ctx, i, policy, targetSID)
}

// recoverOwnedWSLGuest repairs only a verified owner's Guest startup path.
// Package installation remains governed by the existing transaction checks.
func recoverOwnedWSLGuest(ctx context.Context, opts Options, i *installer, policy wslPolicy, initialErr error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !probeWSLRuntime(ctx, i).ready {
		return fmt.Errorf("%w: WSL runtime is not confirmed ready for VMP recovery", initialErr)
	}
	if err := prepareVMPForWSL2(ctx, i, policy); err != nil {
		if errors.Is(err, ErrRebootRequired) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return fmt.Errorf("%w; VMP recovery failed: %v", initialErr, err)
	}
	reused, err := checkExistingProductDistro(ctx, opts, i)
	if err != nil {
		return fmt.Errorf("WSL2 Guest remains unavailable after VMP verification: %w; initial probe: %v", err, initialErr)
	}
	if !reused {
		return fmt.Errorf("%w: owned distribution disappeared after VMP verification", ErrWSLUnknown)
	}
	return nil
}

func checkMachineWSLHistory(ctx context.Context, opts Options, i *installer, policy wslPolicy, targetSID string, probe wslProbeResult) error {
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil {
		return fmt.Errorf("%w: could not inspect machine-wide WSL recovery state: %v; no WSL installer was started", ErrWSLUnknown, err)
	}
	if !ok {
		return nil
	}
	switch guard.Stage {
	case "preflight-failed", "package-installed", "wsl-runtime-ready", "component-prepared", "ubuntu-ready":
		return nil
	case "ubuntu-import-running", "ubuntu-import-prepared", "ubuntu-import-starting", "ubuntu-import-finished":
		if !strings.EqualFold(guard.TargetSID, targetSID) {
			return fmt.Errorf("%w: pending Ubuntu import belongs to SID %s, current target SID is %s; no distro was started", ErrWSLUnknown, guard.TargetSID, targetSID)
		}
		return recoverPendingUbuntuImportGuard(ctx, opts, i, guard)
	case "runtime-recovered":
		if !strings.EqualFold(guard.TargetSID, targetSID) {
			return fmt.Errorf("%w: machine WSL history belongs to SID %s; the current target SID is %s", ErrWSLUnknown, guard.TargetSID, targetSID)
		}
		if probe.ready {
			return nil
		}
		if err := allowHealthyPackageRecovery(ctx, i, policy, targetSID); err != nil {
			if errors.Is(err, ErrRebootRequired) {
				return err
			}
			return fmt.Errorf("%w: WSL was previously recovered but is not currently usable: %v", ErrWSLUnknown, err)
		}
		return nil
	case "winget-prepared", "winget-running", "official-running", "unknown":
		if !strings.EqualFold(guard.TargetSID, targetSID) {
			return fmt.Errorf("%w: machine WSL transaction belongs to SID %s; the current target SID is %s. Resolve it from the owning account before starting another installer", ErrWSLUnknown, guard.TargetSID, targetSID)
		}
		activity, activityErr := processActivityFor(i, guard.PID, guard.ProcessCreated)
		hasProcessReference := guard.PID > 0 || guard.ProcessCreated > 0
		if activity == processActivityActive {
			return fmt.Errorf("%w: a WSL package operation started for SID %s and its recorded process is still active; wait for it to finish before rerunning Setup", ErrWSLUnknown, guard.TargetSID)
		}
		if hasProcessReference && (activity == processActivityUnknown || activityErr != nil) {
			return fmt.Errorf("%w: the prior WSL process state cannot be verified (%v); inspect Store downloads and Task Manager, then rerun Setup only after WSL is usable", ErrWSLUnknown, activityErr)
		}
		if !probe.ready {
			if err := allowHealthyPackageRecovery(ctx, i, policy, targetSID); err != nil {
				if errors.Is(err, ErrRebootRequired) {
					return err
				}
				return fmt.Errorf("%w: prior WSL installation is unresolved: %v. Check Microsoft Store and WinGet diagnostics; restart Windows if a feature is pending, then rerun Setup", ErrWSLUnknown, err)
			}
		}
		guard.Stage = "runtime-recovered"
		guard.UpdatedAt = time.Now().UTC()
		if err := writeMachineWSLGuard(i, guard); err != nil {
			return fmt.Errorf("%w: WSL is usable or its verified package can resume component preparation, but machine recovery could not be recorded: %v", ErrWSLUnknown, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported machine WSL recovery stage %q; no installer was started", ErrWSLUnknown, guard.Stage)
	}
}

func checkPerUserWSLHistory(ctx context.Context, i *installer, policy wslPolicy, targetSID string, record *wslInstallRecord, probe wslProbeResult) error {
	activity, activityErr := processActivityFor(i, record.PID, record.ProcessCreated)
	hasProcessReference := record.PID > 0 || record.ProcessCreated > 0
	if activity == processActivityActive {
		return fmt.Errorf("%w: the previous WinGet process is still active; Setup will not continue while its Store operation may be running", ErrWSLUnknown)
	}
	if hasProcessReference && (activity == processActivityUnknown || activityErr != nil) {
		return fmt.Errorf("%w: the previous WinGet process state cannot be verified (%v); check Store and Task Manager before rerunning Setup", ErrWSLUnknown, activityErr)
	}
	if !probe.ready {
		if err := allowHealthyPackageRecovery(ctx, i, policy, targetSID); err != nil {
			if errors.Is(err, ErrRebootRequired) {
				return err
			}
			return reportUnknownWSLAttempt(ctx, i, policy, record, "previous install remains unresolved: "+err.Error())
		}
	}
	record.Stage = "runtime-recovered"
	record.RuntimeRecheck = "current WSL state permits resuming package or system-component preparation without a second package installer"
	record.Detail = "a later Setup run verified current WSL state after the prior uncertain attempt"
	record.UpdatedAt = time.Now().UTC()
	if err := writeWSLInstallRecord(*record); err != nil {
		return fmt.Errorf("%w: recovered WSL state could not be recorded: %v", ErrWSLUnknown, err)
	}
	return nil
}

func allowHealthyPackageRecovery(ctx context.Context, i *installer, policy wslPolicy, targetSID string) error {
	states, featureErr := queryWSLFeatureStates(ctx, i, policy)
	if featureErr == nil && hasPendingWSLFeature(states) {
		return fmt.Errorf("%w: a WSL Windows feature is pending; restart Windows and rerun Setup", ErrRebootRequired)
	}
	packageState, packageErr := queryWSLAppxState(ctx, i, targetSID)
	if packageErr != nil {
		return fmt.Errorf("could not verify the official WSL package: %w", packageErr)
	}
	if !packageState.healthy {
		if featureErr != nil {
			return fmt.Errorf("WSL runtime is unavailable; package state is %s and Windows feature state is unknown: %v", packageState.detail, featureErr)
		}
		return fmt.Errorf("WSL runtime is unavailable and the official WSL package is not healthy: %s", packageState.detail)
	}
	if featureErr != nil {
		return fmt.Errorf("official WSL package is healthy but Windows feature state is unknown: %w", featureErr)
	}
	return nil
}

func processActivityFor(i *installer, pid int, createdAt int64) (processActivityState, error) {
	if i.processActivity != nil {
		return i.processActivity(pid, createdAt)
	}
	return inspectProcessInstanceActivity(pid, createdAt)
}

func wslRecordNeedsRecovery(stage string) bool {
	switch stage {
	case "unknown", "winget-prepared", "winget-running", "official-running", "runtime-recovered":
		return true
	default:
		return false
	}
}

type wslInstallOptions struct {
	install        bool
	noDistribution bool
	webDownload    bool
	update         bool
}

func queryWSLInstallOptions(ctx context.Context, i *installer, timeout time.Duration) (wslInstallOptions, error) {
	helpCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, commandErr := i.runDiagOutput(helpCtx, sysExe("wsl.exe"), "--help")
	if err := helpCtx.Err(); err != nil {
		return wslInstallOptions{}, err
	}
	options := wslInstallOptions{
		install:        hasHelpOption(output, "--install"),
		noDistribution: hasHelpOption(output, "--no-distribution"),
		webDownload:    hasHelpOption(output, "--web-download"),
		update:         hasHelpOption(output, "--update"),
	}
	if !validWSLHelpText(output, commandErr != nil) {
		if commandErr != nil {
			return wslInstallOptions{}, fmt.Errorf("wsl --help produced no usable command list: %w", commandErr)
		}
		return wslInstallOptions{}, errors.New("wsl --help produced no usable command list")
	}
	if commandErr != nil {
		code, ok := commandExitCode(commandErr)
		if !ok {
			return wslInstallOptions{}, commandErr
		}
		i.printf("wsl --help exited with code %d, but its command list was parsed successfully\n", code)
	}
	return options, nil
}

func validWSLHelpText(help []byte, requireStructure bool) bool {
	commands := []string{"--install", "--update", "--status", "--help", "--list"}
	count := 0
	for _, command := range commands {
		if hasHelpOption(help, command) {
			count++
		}
	}
	if count == 0 {
		return false
	}
	if !requireStructure {
		return true
	}
	listedLines := 0
	for _, line := range strings.Split(string(normalizeDiagnostic(help)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, command := range commands {
			if hasHelpOption([]byte(line), command) {
				listedLines++
				break
			}
		}
		first := strings.Trim(fields[0], "`'\"()[]{}:,.;：，。；（）【】")
		if (strings.EqualFold(first, "wsl") || strings.EqualFold(first, "wsl.exe")) && len(fields) > 1 {
			first = strings.Trim(fields[1], "`'\"()[]{}:,.;：，。；（）【】")
		}
		for _, command := range commands {
			if first == command {
				return true
			}
		}
	}
	return listedLines >= 2
}

func hasHelpOption(help []byte, option string) bool {
	for _, field := range strings.Fields(string(normalizeDiagnostic(help))) {
		field = strings.Trim(field, "`'\"()[]{}:,.;：，。；（）【】")
		if field == option {
			return true
		}
	}
	return false
}

func ensureLegacyWSL(ctx context.Context, options wslInstallOptions, states map[string]wslFeatureState, featureErr error, i *installer, policy wslPolicy) error {
	i.printf("WSL CLI does not advertise --no-distribution; the compatibility path will not run bare wsl --install\n")
	if featureErr != nil {
		return fmt.Errorf("%w: WSL CLI install options are limited and Windows feature state could not be verified: %v; no installation command was started. See setup.log for details", ErrWSLUnknown, featureErr)
	}

	missing := missingWSLFeatures(states)
	if len(missing) > 0 {
		i.printf("Enabling only confirmed disabled WSL Windows features with DISM; a restart is required before continuing\n")
		if _, err := enableMissingWSLFeatures(ctx, i, policy, missing); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("%w: enabling WSL Windows features timed out: %v; no WSL install command was started. See setup.log for details", ErrWSLTimeout, err)
			}
			if errors.Is(err, ErrWSLPermission) {
				return fmt.Errorf("%w: could not enable confirmed missing WSL Windows features: %v. See setup.log for details", ErrWSLPermission, err)
			}
			return fmt.Errorf("%w: could not enable confirmed missing WSL Windows features: %v. See setup.log for details", ErrWSLInstallFailed, err)
		}
		return fmt.Errorf("%w: confirmed missing WSL Windows features were enabled; restart Windows and run Setup again", ErrRebootRequired)
	}

	if options.update {
		return fmt.Errorf("%w: this legacy WSL CLI advertises --update, but that command may open an interactive installation prompt and Setup cannot guarantee unattended execution. No WSL install command was started. From PowerShell under the WSL-owning account, run `wsl.exe --update` manually, verify `wsl.exe --status` or `wsl.exe --list --quiet`, then rerun Setup. See setup.log for details", ErrWSLUnsupported)
	}
	return fmt.Errorf("%w: this legacy WSL CLI does not advertise --no-distribution or --update, and bare wsl --install could add an unwanted distribution. No WSL install command was started. Complete WSL setup manually for the WSL-owning account, verify `wsl.exe --status` or `wsl.exe --list --quiet`, then rerun Setup. See setup.log for details", ErrWSLUnsupported)
}

func missingWSLFeatures(states map[string]wslFeatureState) []string {
	missing := make([]string, 0, len(wslFeatures))
	for _, feature := range wslFeatures {
		if featureNeedsEnable(states[feature]) {
			missing = append(missing, feature)
		}
	}
	return missing
}

func enableMissingWSLFeatures(ctx context.Context, i *installer, policy wslPolicy, missing []string) (bool, error) {
	dismCtx, cancel := context.WithTimeout(ctx, policy.featureTimeout)
	defer cancel()
	rebootRequired := false
	for _, feature := range missing {
		if err := ctx.Err(); err != nil {
			return rebootRequired, err
		}
		if err := dismEnable(dismCtx, i, feature); err != nil {
			if errors.Is(err, ErrRebootRequired) {
				rebootRequired = true
				continue
			}
			return rebootRequired, fmt.Errorf("%s: %w", feature, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return rebootRequired, err
	}
	return rebootRequired, nil
}

type wslInstallAttempt struct {
	commandErr    error
	commandCtxErr error
	ready         bool
	probeErr      error
	name          string
}

func runWSLInstallAttempt(ctx context.Context, i *installer, policy wslPolicy, args ...string) wslInstallAttempt {
	name := "wsl " + strings.Join(args, " ")
	installCtx, cancel := context.WithTimeout(ctx, policy.installTimeout)
	_, commandErr := i.runDiagOutput(installCtx, sysExe("wsl.exe"), args...)
	commandCtxErr := installCtx.Err()
	cancel()
	if ctx.Err() != nil {
		return wslInstallAttempt{name: name, commandErr: commandErr, commandCtxErr: ctx.Err(), probeErr: ctx.Err()}
	}
	if errors.Is(commandCtxErr, context.DeadlineExceeded) {
		i.printf("Official WSL command timed out: %s; rechecking runtime before stopping.\n", name)
	}

	ready, probeErr := waitForWSLRuntime(ctx, i, policy)
	return wslInstallAttempt{
		commandErr: commandErr, commandCtxErr: commandCtxErr,
		ready: ready, probeErr: probeErr, name: name,
	}
}

func waitForWSLRuntime(ctx context.Context, i *installer, policy wslPolicy) (bool, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, policy.verifyTimeout)
	defer cancel()
	deadline := time.Now().Add(policy.verifyTimeout)
	var firstProbe *wslProbeResult
	for {
		probe := probeWSLRuntimeWithLogging(verifyCtx, i, false)
		if firstProbe == nil {
			firstProbe = &probe
		}
		if probe.ready {
			logWSLProbeDiagnostics(*firstProbe, probe)
			return true, nil
		}
		lastErr := probeError(probe)
		if policy.verifyTimeout <= 0 || time.Now().After(deadline) {
			logWSLProbeDiagnostics(*firstProbe, probe)
			return false, lastErr
		}
		if ctx.Err() != nil {
			logWSLProbeDiagnostics(*firstProbe, probe)
			return false, ctx.Err()
		}
		if verifyCtx.Err() != nil {
			logWSLProbeDiagnostics(*firstProbe, probe)
			return false, verifyCtx.Err()
		}
		if err := i.pause(verifyCtx, policy.pollInterval); err != nil {
			logWSLProbeDiagnostics(*firstProbe, probe)
			return false, err
		}
	}
}

func logWSLProbeDiagnostics(first, last wslProbeResult) {
	seen := make([][]byte, 0, 4)
	for _, output := range [][]byte{first.statusOutput, first.listOutput, last.statusOutput, last.listOutput} {
		if len(output) == 0 {
			continue
		}
		duplicate := false
		for _, prior := range seen {
			if bytes.Equal(output, prior) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		seen = append(seen, output)
		_, _ = diag.Write(redactDiagnostic(normalizeDiagnostic(output)))
	}
}

func probeError(probe wslProbeResult) error {
	return fmt.Errorf("wsl --status: %s; wsl --list --quiet: %s", describeCommand("wsl --status", probe.statusErr, nil), describeCommand("wsl --list --quiet", probe.listErr, nil))
}

func (a wslInstallAttempt) blockingError(parent context.Context) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(a.commandCtxErr, context.DeadlineExceeded) || errors.Is(a.probeErr, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s; no second online install will be started while completion is uncertain", ErrWSLTimeout, a.name)
	}
	if code, ok := commandExitCode(a.commandErr); ok {
		switch code {
		case 3010:
			return ErrRebootRequired
		case 5, 740:
			return ErrWSLPermission
		}
	}
	return nil
}

func (a wslInstallAttempt) summary() string {
	command := describeCommand(a.name, a.commandErr, a.commandCtxErr)
	if a.ready {
		return command + "; runtime is ready"
	}
	return command + "; runtime recheck: " + describeCommand("WSL probe", a.probeErr, nil)
}

func commandExitCode(err error) (int, bool) {
	var exitErr interface{ ExitCode() int }
	if !errors.As(err, &exitErr) {
		return 0, false
	}
	return exitErr.ExitCode(), true
}

func describeCommand(name string, err, ctxErr error) string {
	if ctxErr != nil {
		return fmt.Sprintf("%s: %v", name, ctxErr)
	}
	if err == nil {
		return name + ": completed"
	}
	if code, ok := commandExitCode(err); ok {
		return fmt.Sprintf("%s: exit code %d", name, code)
	}
	return fmt.Sprintf("%s: %v", name, err)
}

type wslFeatureQueryAttempt struct {
	method     string
	command    string
	stdout     []byte
	stderr     []byte
	commandErr error
	parseErr   error
	state      wslFeatureState
	hasState   bool
	elapsed    time.Duration
	timedOut   bool
	canceled   bool
}

func queryWSLFeatureStates(ctx context.Context, i *installer, policy wslPolicy) (map[string]wslFeatureState, error) {
	states := make(map[string]wslFeatureState, len(wslFeatures))
	var queryErrors []error
	for _, feature := range wslFeatures {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		state, source, err := queryWSLFeatureState(ctx, i, feature, policy)
		if err != nil {
			queryErrors = append(queryErrors, fmt.Errorf("%s: %w", feature, err))
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		states[feature] = state
		i.printf("Windows feature %s confirmed as %s by %s\n", feature, wslFeatureStateName(state), source)
	}
	if len(queryErrors) > 0 {
		return nil, errors.Join(queryErrors...)
	}
	return states, nil
}

func queryWSLFeatureState(ctx context.Context, i *installer, feature string, policy wslPolicy) (wslFeatureState, string, error) {
	if !containsString(wslFeatures, feature) {
		return wslFeatureUnknown, "", fmt.Errorf("unsupported Windows feature %q", feature)
	}
	timeout := policy.componentQueryTimeout
	if timeout <= 0 {
		timeout = defaultWSLPolicy.componentQueryTimeout
	}
	retries := policy.componentQueryRetries
	if retries < 0 {
		retries = 0
	}

	var powershellAttempts []wslFeatureQueryAttempt
	var powershellCandidate *wslFeatureState
	for attemptNumber := 0; attemptNumber <= retries; attemptNumber++ {
		attempt := runPowerShellFeatureQuery(ctx, i, feature, timeout)
		if ctx.Err() != nil || attempt.canceled {
			powershellAttempts = append(powershellAttempts, attempt)
			for index := range powershellAttempts {
				logWSLFeatureQueryFailure(feature, powershellAttempts[index], false, false)
			}
			logWSLFeatureQueryFinalUnknown(feature, "PowerShell query was canceled")
			if ctx.Err() != nil {
				return wslFeatureUnknown, "", ctx.Err()
			}
			return wslFeatureUnknown, "", context.Canceled
		}
		if attempt.hasState {
			candidate := attempt.state
			powershellCandidate = &candidate
		}
		if attempt.commandErr == nil && attempt.parseErr == nil {
			for index := range powershellAttempts {
				logWSLFeatureQueryFailure(feature, powershellAttempts[index], true, false)
			}
			logWSLFeatureQuerySuccess(feature, attempt, len(powershellAttempts) > 0, false)
			logWSLFeatureQueryFinal(feature, attempt.state, "PowerShell", false)
			return attempt.state, "PowerShell", nil
		}
		powershellAttempts = append(powershellAttempts, attempt)
		if attemptNumber >= retries || attempt.timedOut {
			break
		}
	}
	for index := range powershellAttempts {
		logWSLFeatureQueryFailure(feature, powershellAttempts[index], index < len(powershellAttempts)-1, true)
	}
	if ctx.Err() != nil {
		logWSLFeatureQueryFinalUnknown(feature, "caller context ended before DISM fallback")
		return wslFeatureUnknown, "", ctx.Err()
	}

	dismState, dismAttempts, dismErr := queryWSLFeatureDISM(ctx, i, feature, timeout, retries)
	if dismErr != nil {
		logWSLFeatureQueryFinalUnknown(feature, "PowerShell and DISM could not confirm a component state")
		psErr := summarizeFeatureQueryAttempts(powershellAttempts)
		return wslFeatureUnknown, "", fmt.Errorf("PowerShell query failed (%s); DISM fallback failed (%s)", psErr, dismErr)
	}
	_ = dismAttempts

	if powershellCandidate != nil && *powershellCandidate != dismState {
		_, _ = fmt.Fprintf(diag, "WSL_COMPONENT_QUERY conflict component=%q powershell_candidate=%s dism_state=%s action=safe-recheck\n", feature, wslFeatureStateName(*powershellCandidate), wslFeatureStateName(dismState))
		if ctx.Err() != nil {
			logWSLFeatureQueryFinalUnknown(feature, "caller context ended before contradictory states could be rechecked")
			return wslFeatureUnknown, "", ctx.Err()
		}
		powershellCheck := runPowerShellFeatureQuery(ctx, i, feature, timeout)
		if ctx.Err() != nil {
			logWSLFeatureQueryFailure(feature, powershellCheck, false, true)
			logWSLFeatureQueryFinalUnknown(feature, "caller context ended during contradictory-state recheck")
			return wslFeatureUnknown, "", ctx.Err()
		}
		dismCheck, dismCheckAttempts, dismCheckErr := queryWSLFeatureDISM(ctx, i, feature, timeout, 0)
		if powershellCheck.commandErr == nil && powershellCheck.parseErr == nil {
			logWSLFeatureQuerySuccess(feature, powershellCheck, false, true)
		}
		if powershellCheck.commandErr == nil && powershellCheck.parseErr == nil && dismCheckErr == nil && powershellCheck.state == dismCheck {
			logWSLFeatureQueryFinal(feature, dismCheck, "PowerShell+DISM safe recheck", true)
			return dismCheck, "PowerShell+DISM safe recheck", nil
		}
		if powershellCheck.commandErr != nil || powershellCheck.parseErr != nil {
			logWSLFeatureQueryFailure(feature, powershellCheck, false, true)
		}
		if len(dismCheckAttempts) > 0 && dismCheckErr != nil {
			for index := range dismCheckAttempts {
				logWSLFeatureQueryFailure(feature, dismCheckAttempts[index], false, true)
			}
		}
		logWSLFeatureQueryFinalUnknown(feature, "PowerShell and DISM remained contradictory after safe recheck")
		if ctx.Err() != nil {
			return wslFeatureUnknown, "", ctx.Err()
		}
		return wslFeatureUnknown, "", fmt.Errorf("PowerShell reported %s and DISM reported %s; their safe recheck did not agree", wslFeatureStateName(*powershellCandidate), wslFeatureStateName(dismState))
	}

	logWSLFeatureQueryFinal(feature, dismState, "DISM", true)
	return dismState, "DISM", nil
}

func runPowerShellFeatureQuery(ctx context.Context, i *installer, feature string, timeout time.Duration) wslFeatureQueryAttempt {
	script := fmt.Sprintf("$ErrorActionPreference = 'Stop'; $name = '%s'; $feature = Get-WindowsOptionalFeature -Online -FeatureName $name -ErrorAction Stop; if ($null -eq $feature) { throw 'Feature query returned no object' }; [Console]::WriteLine(('{0}={1}' -f $name, $feature.State.ToString()))", feature)
	name := sysExe("powershell.exe")
	args := []string{"-NoProfile", "-NonInteractive", "-Command", script}
	attempt := runWSLFeatureQueryProcess(ctx, i, "PowerShell", name, args, timeout)
	attempt.state, attempt.hasState, attempt.parseErr = parsePowerShellFeatureState(attempt.stdout, feature)
	return attempt
}

func queryWSLFeatureDISM(ctx context.Context, i *installer, feature string, timeout time.Duration, retries int) (wslFeatureState, []wslFeatureQueryAttempt, error) {
	if err := ctx.Err(); err != nil {
		return wslFeatureUnknown, nil, err
	}
	name, pathErr := trustedSystemExe("dism.exe")
	if pathErr != nil {
		attempt := wslFeatureQueryAttempt{method: "DISM", command: "GetSystemDirectoryW\\dism.exe", commandErr: pathErr}
		logWSLFeatureQueryFailure(feature, attempt, false, true)
		return wslFeatureUnknown, []wslFeatureQueryAttempt{attempt}, pathErr
	}
	args := []string{"/English", "/Online", "/Get-FeatureInfo", "/FeatureName:" + feature}
	attempts := make([]wslFeatureQueryAttempt, 0, retries+1)
	for attemptNumber := 0; attemptNumber <= retries; attemptNumber++ {
		if err := ctx.Err(); err != nil {
			return wslFeatureUnknown, attempts, err
		}
		attempt := runWSLFeatureQueryProcess(ctx, i, "DISM", name, args, timeout)
		attempt.state, attempt.hasState, attempt.parseErr = parseDISMFeatureState(attempt.stdout, feature)
		if ctx.Err() != nil || attempt.canceled {
			attempts = append(attempts, attempt)
			for index := range attempts {
				logWSLFeatureQueryFailure(feature, attempts[index], false, true)
			}
			if ctx.Err() != nil {
				return wslFeatureUnknown, attempts, ctx.Err()
			}
			return wslFeatureUnknown, attempts, context.Canceled
		}
		if attempt.commandErr == nil && attempt.parseErr == nil {
			for index := range attempts {
				logWSLFeatureQueryFailure(feature, attempts[index], true, true)
			}
			logWSLFeatureQuerySuccess(feature, attempt, len(attempts) > 0, true)
			return attempt.state, attempts, nil
		}
		attempts = append(attempts, attempt)
		if attemptNumber >= retries || attempt.timedOut {
			break
		}
	}
	for index := range attempts {
		logWSLFeatureQueryFailure(feature, attempts[index], index < len(attempts)-1, true)
	}
	return wslFeatureUnknown, attempts, errors.New(summarizeFeatureQueryAttempts(attempts))
}

func runWSLFeatureQueryProcess(ctx context.Context, i *installer, method, name string, args []string, timeout time.Duration) wslFeatureQueryAttempt {
	attempt := wslFeatureQueryAttempt{method: method, command: formatFeatureQueryCommand(name, args)}
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	started := time.Now()
	attempt.stdout, attempt.stderr, attempt.commandErr = i.runDiagOutputStreams(queryCtx, name, args...)
	attempt.elapsed = time.Since(started)
	queryErr := queryCtx.Err()
	parentErr := ctx.Err()
	cancel()
	attempt.timedOut = errors.Is(queryErr, context.DeadlineExceeded) || errors.Is(attempt.commandErr, context.DeadlineExceeded)
	attempt.canceled = errors.Is(parentErr, context.Canceled) || errors.Is(attempt.commandErr, context.Canceled)
	return attempt
}

func formatFeatureQueryCommand(name string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, strconv.Quote(name))
	for _, arg := range args {
		parts = append(parts, strconv.Quote(arg))
	}
	return strings.Join(parts, " ")
}

func parsePowerShellFeatureState(output []byte, expected string) (wslFeatureState, bool, error) {
	var state wslFeatureState
	found := false
	for _, line := range strings.Split(strings.TrimPrefix(string(normalizeDiagnostic(output)), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return wslFeatureUnknown, false, fmt.Errorf("PowerShell output contains an unexpected line")
		}
		if !strings.EqualFold(strings.TrimSpace(name), expected) {
			return wslFeatureUnknown, false, fmt.Errorf("PowerShell output named component %q, expected %q", strings.TrimSpace(name), expected)
		}
		if found {
			return wslFeatureUnknown, false, fmt.Errorf("PowerShell output repeated component %q", expected)
		}
		state = parseWSLFeatureState(value)
		if state == wslFeatureUnknown {
			return state, false, fmt.Errorf("PowerShell output contained an unknown state for %q", expected)
		}
		found = true
	}
	if !found {
		return wslFeatureUnknown, false, fmt.Errorf("PowerShell output omitted component %q", expected)
	}
	return state, true, nil
}

func parseDISMFeatureState(output []byte, expected string) (wslFeatureState, bool, error) {
	var featureName, stateValue string
	featureCount, stateCount := 0, 0
	completed := false
	for _, line := range strings.Split(strings.TrimPrefix(string(normalizeDiagnostic(output)), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if strings.EqualFold(line, "The operation completed successfully.") {
			completed = true
		}
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(label)) {
		case "feature name":
			featureCount++
			featureName = strings.TrimSpace(value)
		case "state":
			stateCount++
			stateValue = strings.TrimSpace(value)
		}
	}
	if !completed || featureCount != 1 || stateCount != 1 {
		return wslFeatureUnknown, false, fmt.Errorf("DISM output was incomplete or did not report exactly one Feature Name and State")
	}
	if !strings.EqualFold(featureName, expected) {
		return wslFeatureUnknown, false, fmt.Errorf("DISM output named component %q, expected %q", featureName, expected)
	}
	state := parseWSLFeatureState(stateValue)
	if state == wslFeatureUnknown {
		return state, false, fmt.Errorf("DISM output contained an unknown state for %q", expected)
	}
	return state, true, nil
}

func logWSLFeatureQueryFailure(feature string, attempt wslFeatureQueryAttempt, retried, dismFallback bool) {
	exitCode := "unknown"
	if attempt.commandErr == nil {
		exitCode = "0"
	} else if code, ok := commandExitCode(attempt.commandErr); ok {
		exitCode = strconv.Itoa(code)
	}
	reason := ""
	if attempt.commandErr != nil {
		reason = attempt.commandErr.Error()
	}
	if attempt.parseErr != nil {
		if reason != "" {
			reason += "; "
		}
		reason += attempt.parseErr.Error()
	}
	stdout := string(redactDiagnostic(normalizeDiagnostic(attempt.stdout)))
	stderr := string(redactDiagnostic(normalizeDiagnostic(attempt.stderr)))
	_, _ = fmt.Fprintf(diag, "WSL_COMPONENT_QUERY failed component=%q method=%s command=%q elapsed=%s exit_code=%s timed_out=%t canceled=%t retried=%t dism_fallback=%t error=%q stdout=%q stderr=%q\n",
		feature, attempt.method, attempt.command, attempt.elapsed.Round(time.Microsecond), exitCode, attempt.timedOut, attempt.canceled, retried, dismFallback, reason, stdout, stderr)
}

func logWSLFeatureQuerySuccess(feature string, attempt wslFeatureQueryAttempt, retried, dismFallback bool) {
	stdout := string(redactDiagnostic(normalizeDiagnostic(attempt.stdout)))
	stderr := string(redactDiagnostic(normalizeDiagnostic(attempt.stderr)))
	_, _ = fmt.Fprintf(diag, "WSL_COMPONENT_QUERY success component=%q method=%s command=%q elapsed=%s exit_code=0 retried=%t dism_fallback=%t stdout=%q stderr=%q\n",
		feature, attempt.method, attempt.command, attempt.elapsed.Round(time.Microsecond), retried, dismFallback, stdout, stderr)
}

func logWSLFeatureQueryFinal(feature string, state wslFeatureState, source string, dismFallback bool) {
	_, _ = fmt.Fprintf(diag, "WSL_COMPONENT_QUERY final component=%q state=%s source=%q dism_fallback=%t\n", feature, wslFeatureStateName(state), source, dismFallback)
}

func logWSLFeatureQueryFinalUnknown(feature, reason string) {
	_, _ = fmt.Fprintf(diag, "WSL_COMPONENT_QUERY final component=%q state=Unknown source=none error=%q\n", feature, reason)
}

func summarizeFeatureQueryAttempts(attempts []wslFeatureQueryAttempt) string {
	parts := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		detail := attempt.method
		switch {
		case attempt.canceled:
			detail += " canceled"
		case attempt.timedOut:
			detail += " timed out"
		case attempt.commandErr != nil:
			if code, ok := commandExitCode(attempt.commandErr); ok {
				detail += fmt.Sprintf(" exited with code %d", code)
			} else {
				detail += " failed to run"
			}
		case attempt.parseErr != nil:
			detail += " returned invalid component output"
		default:
			detail += " did not confirm a component state"
		}
		parts = append(parts, detail)
	}
	return strings.Join(parts, "; ")
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func parseWSLFeatureState(value string) wslFeatureState {
	normalized := normalizeFeatureState(value)
	switch normalized {
	case "enabled":
		return wslFeatureEnabled
	case "disabled":
		return wslFeatureDisabled
	case "disabledwithpayloadremoved":
		return wslFeatureDisabledWithPayloadRemoved
	case "enablepending":
		return wslFeatureEnablePending
	case "disablepending":
		return wslFeatureDisablePending
	case "installpending":
		return wslFeatureInstallPending
	case "uninstallpending":
		return wslFeatureUninstallPending
	case "notpresent":
		return wslFeatureNotPresent
	case "removed":
		return wslFeatureRemoved
	case "staged":
		return wslFeatureStaged
	default:
		return wslFeatureUnknown
	}
}

func normalizeFeatureState(value string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.TrimSpace(value)))
}

func isPendingWSLFeature(state wslFeatureState) bool {
	switch state {
	case wslFeatureEnablePending, wslFeatureDisablePending, wslFeatureInstallPending, wslFeatureUninstallPending:
		return true
	default:
		return false
	}
}

func hasPendingWSLFeature(states map[string]wslFeatureState) bool {
	for _, name := range wslFeatures {
		if isPendingWSLFeature(states[name]) {
			return true
		}
	}
	return false
}

func featureNeedsEnable(state wslFeatureState) bool {
	switch state {
	case wslFeatureDisabled, wslFeatureDisabledWithPayloadRemoved, wslFeatureNotPresent, wslFeatureRemoved, wslFeatureStaged:
		return true
	default:
		return false
	}
}

func wslFeatureStateName(state wslFeatureState) string {
	switch state {
	case wslFeatureEnabled:
		return "Enabled"
	case wslFeatureDisabled:
		return "Disabled"
	case wslFeatureDisabledWithPayloadRemoved:
		return "DisabledWithPayloadRemoved"
	case wslFeatureEnablePending:
		return "EnablePending"
	case wslFeatureDisablePending:
		return "DisablePending"
	case wslFeatureInstallPending:
		return "InstallPending"
	case wslFeatureUninstallPending:
		return "UninstallPending"
	case wslFeatureNotPresent:
		return "NotPresent"
	case wslFeatureRemoved:
		return "Removed"
	case wslFeatureStaged:
		return "Staged"
	default:
		return "Unknown"
	}
}

func hasFeatureState(states map[string]wslFeatureState, wanted wslFeatureState) bool {
	for _, name := range wslFeatures {
		if states[name] == wanted {
			return true
		}
	}
	return false
}

func finishWSLInstallFailure(ctx context.Context, i *installer, policy wslPolicy, defaultAttempt wslInstallAttempt, webAttempt *wslInstallAttempt) error {
	webSummary := "not available"
	if webAttempt != nil {
		webSummary = webAttempt.summary()
	}
	states, queryErr := queryWSLFeatureStates(ctx, i, policy)
	if queryErr != nil {
		return wslSetupError(ErrWSLInstallFailed, "WSL runtime remained unavailable; Windows feature state could not be confirmed", defaultAttempt.summary(), webSummary+"; feature query: "+queryErr.Error())
	}
	if hasPendingWSLFeature(states) {
		return fmt.Errorf("%w: WSL Windows features are pending; restart Windows and run Setup again", ErrRebootRequired)
	}

	missing := missingWSLFeatures(states)
	if len(missing) > 0 {
		i.printf("WSL installation failed and Windows reports disabled WSL features; enabling only confirmed disabled features with DISM\n")
		rebootRequired, err := enableMissingWSLFeatures(ctx, i, policy, missing)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return wslSetupError(ErrWSLTimeout, "enabling confirmed missing Windows features timed out", defaultAttempt.summary(), webSummary+"; DISM: "+err.Error())
			}
			if errors.Is(err, ErrWSLPermission) {
				return wslSetupError(ErrWSLPermission, "could not enable confirmed missing Windows features", defaultAttempt.summary(), webSummary+"; DISM: "+err.Error())
			}
			return wslSetupError(ErrWSLInstallFailed, "could not enable confirmed missing Windows features", defaultAttempt.summary(), webSummary+"; DISM: "+err.Error())
		}
		if rebootRequired {
			return fmt.Errorf("%w: WSL Windows features were enabled and require a restart; run Setup again after restarting Windows", ErrRebootRequired)
		}

		states, queryErr = queryWSLFeatureStates(ctx, i, policy)
		if queryErr == nil && hasPendingWSLFeature(states) {
			return fmt.Errorf("%w: WSL Windows features are pending; restart Windows and run Setup again", ErrRebootRequired)
		}
		ready, probeErr := waitForWSLRuntime(ctx, i, policy)
		if ready {
			return nil
		}
		if probeErr != nil {
			i.printf("WSL runtime remains unavailable after enabling confirmed features: %v\n", probeErr)
		}
	}
	return wslSetupError(ErrWSLInstallFailed, "WSL runtime remained unavailable after the available online paths", defaultAttempt.summary(), webSummary)
}

func dismEnable(ctx context.Context, i *installer, feature string) error {
	err := i.run(ctx, sysExe("dism.exe"), "/online", "/enable-feature", "/featurename:"+feature, "/all", "/norestart")
	if err == nil {
		return nil
	}
	if code, ok := commandExitCode(err); ok {
		switch code {
		case 3010:
			return fmt.Errorf("%w: DISM enabled %s and requires a restart", ErrRebootRequired, feature)
		case 5, 740:
			return fmt.Errorf("%w: DISM exit code %d", ErrWSLPermission, code)
		}
	}
	return err
}

func wslSetupError(kind error, reason, defaultResult, webResult string) error {
	return fmt.Errorf("%w: %s\nDefault online installation: %s\nweb-download: %s\nFlashServer setup cannot continue. Check network connectivity and the Windows environment, then retry. See setup.log for details.", kind, reason, defaultResult, webResult)
}

func stopWSLAfterBlock(kind error, stage, defaultResult, webResult string) error {
	if errors.Is(kind, ErrRebootRequired) {
		return fmt.Errorf("%w: %s; default online result: %s; web-download result: %s", ErrRebootRequired, stage, defaultResult, webResult)
	}
	if errors.Is(kind, ErrWSLPermission) {
		return fmt.Errorf("%w: %s; default online result: %s; web-download result: %s; run Setup from an elevated account and retry", ErrWSLPermission, stage, defaultResult, webResult)
	}
	if errors.Is(kind, ErrWSLTimeout) {
		return wslSetupError(ErrWSLTimeout, stage+": runtime is not confirmed ready. No second installer was started. Wait for the timed-out installer and its child processes to exit; restart Windows if completion remains uncertain", defaultResult, webResult)
	}
	if errors.Is(kind, context.Canceled) {
		return fmt.Errorf("%w: user cancelled %s; no fallback installer started", context.Canceled, stage)
	}
	return kind
}
