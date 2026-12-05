//go:build windows

package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testTargetSID = "S-1-5-21-100"

func newWingetFixture(t *testing.T) (*installer, *fakeWSLRunner, string) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	installDir := t.TempDir()
	wingetPath := filepath.Join(installDir, "winget.exe")
	if err := os.WriteFile(wingetPath, []byte("test executable placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	entry, err := json.Marshal(wingetEntry{
		Name:              wingetInstallerPackageName,
		PackageFamilyName: wingetInstallerFamily,
		Publisher:         "CN=Microsoft Corporation, O=Microsoft Corporation",
		InstallLocation:   installDir,
		Executable:        wingetPath,
		SignatureStatus:   "Valid",
		SignerSubject:     "CN=Microsoft Corporation, O=Microsoft Corporation",
	})
	if err != nil {
		t.Fatal(err)
	}
	helperText := []byte("--id --exact --source --silent --accept-source-agreements --accept-package-agreements --disable-interactivity --verbose-logs --no-upgrade")
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":          failedProbe(),
		"wsl --list --quiet":    failedProbe(),
		"wsl --help":            {standardHelp(true)},
		"features":              {featureReply("Disabled", "Disabled")},
		"winget-entry":          {{output: string(entry)}},
		"winget install --help": {{output: string(helperText)}},
		"wsl-appx":              {{output: "[]"}},
	}}
	i := newFakeInstaller(t, runner)
	i.identity = func() (string, string, error) { return testTargetSID, testTargetSID, nil }
	return i, runner, wingetPath
}

func officialWSLAppxEntry(sid string) wslAppxEntry {
	return wslAppxEntry{
		Name:                          wslStorePackageName,
		PackageFamilyName:             wslStorePackageFamily,
		Publisher:                     "CN=Microsoft Corporation, O=Microsoft Corporation",
		Status:                        "Ok",
		TargetSID:                     sid,
		RegistrationSource:            "Get-AppxPackage -User",
		PackageUserInformationPresent: true,
	}
}

func wslAppxReply(entries ...wslAppxEntry) fakeWSLReply {
	data, _ := json.Marshal(entries)
	return fakeWSLReply{output: string(data)}
}

func healthyWSLAppxReply(sid string) fakeWSLReply {
	entry := officialWSLAppxEntry(sid)
	entry.PackageUserInformation = []wslAppxUserInfo{{UserSID: sid, InstallState: "Installed"}}
	return wslAppxReply(entry)
}

func emptyUserInfoWSLAppxReply(sid string) fakeWSLReply {
	return wslAppxReply(officialWSLAppxEntry(sid))
}

func unhealthyWSLAppxReply(status string) fakeWSLReply {
	entry := officialWSLAppxEntry(testTargetSID)
	entry.Status = status
	entry.PackageUserInformation = []wslAppxUserInfo{{UserSID: testTargetSID, InstallState: "Installed"}}
	return wslAppxReply(entry)
}

func TestQueryWSLAppxStateUsesTargetSIDAndAcceptsEmptyPackageUserInformation(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{emptyUserInfoWSLAppxReply(testTargetSID)}

	state, err := queryWSLAppxState(context.Background(), i, testTargetSID)
	if err != nil || !state.present || !state.healthy {
		t.Fatalf("state=%+v err=%v, want official target-user package despite empty PackageUserInformation", state, err)
	}
	if !strings.Contains(state.detail, "Get-AppxPackage -User "+testTargetSID) || !strings.Contains(state.detail, "PackageUserInformation was empty") {
		t.Fatalf("detail does not record the actual registration evidence: %q", state.detail)
	}
	call := strings.Join(flattenCalls(runner.calls), " ")
	if !strings.Contains(call, "Get-AppxPackage -User $targetSid") || !strings.Contains(call, "$targetSid = '"+testTargetSID+"'") {
		t.Fatalf("query did not use the specified target SID: %s", call)
	}
}

func TestQueryWSLAppxStateAcceptsMatchingPackageUserInformation(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{healthyWSLAppxReply(testTargetSID)}
	state, err := queryWSLAppxState(context.Background(), i, testTargetSID)
	if err != nil || !state.healthy || !strings.Contains(state.detail, "matching Installed entry") {
		t.Fatalf("state=%+v err=%v, want matching target-user entry accepted", state, err)
	}
}

func TestQueryWSLAppxStateMissingPackageIsNotHealthy(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}}
	state, err := queryWSLAppxState(context.Background(), i, testTargetSID)
	if err != nil || state.present || state.healthy {
		t.Fatalf("state=%+v err=%v, want absent package", state, err)
	}
}

func TestQueryWSLAppxStateFailureRemainsUnknown(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{{err: errors.New("Access is denied")}}
	_, err := queryWSLAppxState(context.Background(), i, testTargetSID)
	if err == nil || !strings.Contains(err.Error(), "Get-AppxPackage -User") {
		t.Fatalf("query error=%v, want target-user query failure", err)
	}
}

func TestWSLAppxIdentityAndExplicitUserInformationConflictsAreRejected(t *testing.T) {
	base := officialWSLAppxEntry(testTargetSID)
	base.PackageUserInformation = []wslAppxUserInfo{{UserSID: testTargetSID, InstallState: "Installed"}}
	tests := []struct {
		name   string
		mutate func(*wslAppxEntry)
	}{
		{name: "wrong name", mutate: func(e *wslAppxEntry) { e.Name = "Other.Package" }},
		{name: "wrong family", mutate: func(e *wslAppxEntry) { e.PackageFamilyName = "Other.Package_family" }},
		{name: "wrong publisher", mutate: func(e *wslAppxEntry) { e.Publisher = "CN=Other Publisher" }},
		{name: "bad status", mutate: func(e *wslAppxEntry) { e.Status = "Error" }},
		{name: "wrong queried SID", mutate: func(e *wslAppxEntry) { e.TargetSID = "S-1-5-21-other" }},
		{name: "wrong query source", mutate: func(e *wslAppxEntry) { e.RegistrationSource = "Get-AppxPackage" }},
		{name: "target not installed", mutate: func(e *wslAppxEntry) { e.PackageUserInformation[0].InstallState = "Staged" }},
		{name: "other SID only", mutate: func(e *wslAppxEntry) { e.PackageUserInformation[0].UserSID = "S-1-5-21-other" }},
		{name: "duplicate target entries", mutate: func(e *wslAppxEntry) {
			e.PackageUserInformation = append(e.PackageUserInformation, e.PackageUserInformation[0])
		}},
		{name: "entries with unavailable property", mutate: func(e *wslAppxEntry) { e.PackageUserInformationPresent = false }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			entry := base
			entry.PackageUserInformation = append([]wslAppxUserInfo(nil), base.PackageUserInformation...)
			test.mutate(&entry)
			state := assessWSLAppxEntry(entry, testTargetSID)
			if state.healthy {
				t.Fatalf("conflicting package evidence was accepted: %+v", state)
			}
		})
	}
}

func TestWingetStoreSuccessVerifiesPackageAndContinues(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.add("wsl-appx", emptyUserInfoWSLAppxReply(testTargetSID), emptyUserInfoWSLAppxReply(testTargetSID))
	runner.add("wsl --status", fakeWSLReply{output: "Default Version: 2"}, fakeWSLReply{output: "Default Version: 2"})
	runner.add("features", featureReply("Disabled", "Enabled"), featureReply("Disabled", "Enabled"))
	var installArgs []string
	i.wingetRun = func(_ context.Context, _ string, args []string, _ string) childProcessResult {
		installArgs = append([]string(nil), args...)
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 321, processCreated: 456, startedAt: time.Now()}
	}

	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("ensure WSL through Store: %v", err)
	}
	joined := strings.Join(installArgs, " ")
	for _, want := range []string{"--id 9P9TQF7MRM4R", "--exact", "--source msstore", "--silent", "--disable-interactivity", "--verbose-logs", "--no-upgrade"} {
		if !strings.Contains(joined, want) {
			t.Errorf("WinGet arguments %q do not contain %q", joined, want)
		}
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("official package installer ran after successful WinGet verification: %v", runner.calls)
	}
	record, ok, err := readWSLInstallRecord()
	if err != nil || !ok {
		t.Fatalf("read success record: ok=%v err=%v", ok, err)
	}
	if record.Stage != "package-installed" || record.ExitCode == nil || *record.ExitCode != 0 || record.TargetSID != testTargetSID {
		t.Fatalf("unexpected success record: %+v", record)
	}
	if _, err := os.Stat(record.LogPath); err != nil {
		t.Fatalf("WinGet diagnostic file was not retained: %v", err)
	}
}

func TestWingetZeroExitWithDisabledVMPPreparesComponentAfterStatusTimeoutAndListSuccess(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.add("wsl-appx", emptyUserInfoWSLAppxReply(testTargetSID), emptyUserInfoWSLAppxReply(testTargetSID))
	runner.add("wsl --status", fakeWSLReply{err: context.DeadlineExceeded}, fakeWSLReply{err: context.DeadlineExceeded})
	runner.add("wsl --list --quiet", fakeWSLReply{err: fakeProcessExit{code: 1}}, fakeWSLReply{output: "flashserver_ubuntu"}, fakeWSLReply{output: "flashserver_ubuntu"})
	runner.add("features", featureReply("Disabled", "Disabled"), featureReply("Disabled", "Disabled"), featureReply("Disabled", "Disabled"))
	runner.add("dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart", fakeWSLReply{})
	wingetStarted := false
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		wingetStarted = true
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 421, processCreated: 561, startedAt: time.Now()}
	}

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want component preparation/restart after verified Store package", err)
	}
	if !wingetStarted || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("unexpected installation routes after WinGet success: %v", runner.calls)
	}
	if countWSLCall(runner.calls, "/featurename:VirtualMachinePlatform") != 1 {
		t.Fatalf("VirtualMachinePlatform was not the only component prepared: %v", runner.calls)
	}
}

func TestWingetHelpFlagsAcceptCommaSeparatedAliases(t *testing.T) {
	help := []byte("  --id <ID>\n  -e,--exact\n  -s,--source <SOURCE>\n  -h,--silent\n  --accept-source-agreements\n  --accept-package-agreements\n  --disable-interactivity\n  --verbose,--verbose-logs\n")
	flags, err := parseWingetInstallFlags(help)
	if err != nil || flags.noUpgrade {
		t.Fatalf("parse comma-alias help: flags=%+v err=%v", flags, err)
	}
	for _, flag := range []string{"--exact", "--source", "--silent", "--verbose-logs"} {
		if !helpSupportsOption(help, flag) {
			t.Errorf("comma-separated long alias %s was missed in %q", flag, help)
		}
	}
}

func TestWingetZeroExitWithBadPackageRecheckStopsWithoutFallback(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, unhealthyWSLAppxReply("DeploymentInProgress")}
	runner.add("features", featureReply("Disabled", "Enabled"))
	runner.add("wsl --status", fakeWSLReply{output: "Default Version: 2"})
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 322, processCreated: 457, startedAt: time.Now()}
	}

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want Unknown after package recheck conflict", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("second installer started after WinGet: %v", runner.calls)
	}
	record, ok, readErr := readWSLInstallRecord()
	if readErr != nil || !ok || record.Stage != "unknown" {
		t.Fatalf("record=%+v ok=%v err=%v, want unknown", record, ok, readErr)
	}
}

func TestExistingUnhealthyStorePackageBlocksEveryInstaller(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl-appx"] = []fakeWSLReply{unhealthyWSLAppxReply("DeploymentInProgress")}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want an unresolved existing package state", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("an existing partial package state started another installer: %v", runner.calls)
	}
}

func TestWingetNonzeroExitRechecksAndDoesNotFallback(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		return childProcessResult{started: true, finished: true, exitCode: 17, exitErr: fakeProcessExit{code: 17}, pid: 323, processCreated: 458, startedAt: time.Now()}
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want Unknown after a started process failed", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("unsafe fallback ran after WinGet start: %v", runner.calls)
	}
	record, ok, readErr := readWSLInstallRecord()
	if readErr != nil || !ok || record.Stage != "unknown" || record.ExitCode == nil || *record.ExitCode != 17 {
		t.Fatalf("record=%+v ok=%v err=%v, want recorded nonzero Unknown", record, ok, readErr)
	}
}

func TestWingetTimeoutLeavesProcessUnknownAndDoesNotFallback(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	policy := testWSLPolicy()
	policy.wingetTimeout = 5 * time.Millisecond
	i.wingetRun = func(ctx context.Context, _ string, _ []string, _ string) childProcessResult {
		<-ctx.Done()
		return childProcessResult{started: true, pid: 324, processCreated: 459, startedAt: time.Now()}
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	if !errors.Is(err, ErrWSLTimeout) {
		t.Fatalf("error=%v, want timeout", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("official installer started after an uncertain WinGet timeout: %v", runner.calls)
	}
	record, ok, readErr := readWSLInstallRecord()
	if readErr != nil || !ok || record.Stage != "unknown" || !record.TimedOut {
		t.Fatalf("record=%+v ok=%v err=%v, want timed-out Unknown", record, ok, readErr)
	}
}

func TestWingetCancellationLeavesProcessUnknownAndDoesNotFallback(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		cancel()
		return childProcessResult{started: true, pid: 325, processCreated: 460, startedAt: time.Now()}
	}
	err := ensureWSLWithPolicy(ctx, Options{}, i, testWSLPolicy())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want cancellation", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("official installer started after cancellation: %v", runner.calls)
	}
	record, ok, readErr := readWSLInstallRecord()
	if readErr != nil || !ok || record.Stage != "unknown" || !record.Canceled {
		t.Fatalf("record=%+v ok=%v err=%v, want canceled Unknown", record, ok, readErr)
	}
}

func TestWingetNaturalExitDuringCancellationIsNotAccepted(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		cancel()
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 326, processCreated: 461, startedAt: time.Now()}
	}
	err := ensureWSLWithPolicy(ctx, Options{}, i, testWSLPolicy())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want cancellation even if WinGet exited during the race", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("official installer started after a canceled WinGet run: %v", runner.calls)
	}
	record, ok, readErr := readWSLInstallRecord()
	if readErr != nil || !ok || record.Stage != "unknown" || !record.Canceled || record.ExitCode == nil || *record.ExitCode != 0 {
		t.Fatalf("record=%+v ok=%v err=%v, want canceled Unknown with the natural exit code", record, ok, readErr)
	}
}

func TestWingetMissingBeforeStartUsesOfficialPathOnce(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["winget-entry"] = nil
	runner.replies["features"] = []fakeWSLReply{featureReply("Disabled", "Disabled"), featureReply("Disabled", "Disabled"), featureReply("Enabled", "Enabled")}
	runner.replies["wsl --help"] = []fakeWSLReply{standardHelp(true), standardHelp(true)}
	runner.replies["wsl --status"] = append(failedProbe(), failedProbe()...)
	runner.replies["wsl --status"] = append(runner.replies["wsl --status"], fakeWSLReply{output: "Default Version: 2"})
	runner.replies["wsl --list --quiet"] = append(failedProbe(), failedProbe()...)
	runner.add("wsl --install --no-distribution", fakeWSLReply{output: "official install"})
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if err != nil {
		t.Fatalf("official fallback: %v", err)
	}
	if countWSLCall(runner.calls, "--install --no-distribution") != 1 {
		t.Fatalf("official path was not called exactly once: %v", runner.calls)
	}
	if countWSLCall(runner.calls, "--install --no-distribution") > 1 || len(runner.calls) == 0 {
		t.Fatalf("unexpected fallback calls: %v", runner.calls)
	}
	if _, ok, err := readWSLInstallRecord(); err != nil || !ok {
		t.Fatalf("preflight failure record missing: ok=%v err=%v", ok, err)
	}
}

func TestExistingInboxOrMSIRuntimeIsReusedWithoutAppxRequirement(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	runner.replies["features"] = []fakeWSLReply{featureReply("Enabled", "Enabled")}
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("reuse existing WSL runtime without AppX registration: %v", err)
	}
	if strings.Contains(strings.Join(flattenCalls(runner.calls), " "), wslStorePackageName) || containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "--install") {
		t.Fatalf("existing runtime was classified as missing: %v", runner.calls)
	}
}

func TestExistingWSLWithMissingVMPStopsForRebootWithoutInstallingPackage(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	runner.replies["features"] = []fakeWSLReply{featureReply("Enabled", "Disabled"), featureReply("Enabled", "Disabled")}
	runner.add("dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart", fakeWSLReply{})
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want reboot after enabling VMP", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("existing runtime was reinstalled: %v", runner.calls)
	}
	if countWSLCall(runner.calls, "/featurename:VirtualMachinePlatform") != 1 {
		t.Fatalf("VirtualMachinePlatform was not the only component prepared: %v", runner.calls)
	}
}

func flattenCalls(calls [][]string) []string {
	flat := make([]string, 0, len(calls))
	for _, call := range calls {
		flat = append(flat, strings.Join(call, " "))
	}
	return flat
}

func TestIdentityMismatchStopsBeforeAnyCommand(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	i.identity = func() (string, string, error) { return "S-1-5-21-admin", testTargetSID, nil }
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || len(runner.calls) != 0 {
		t.Fatalf("error=%v calls=%v, want identity failure before commands", err, runner.calls)
	}
}

func TestUnknownHistoryDoesNotUnlockSecondInstaller(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	record, err := newWSLInstallRecord(testTargetSID, "unknown")
	if err != nil {
		t.Fatal(err)
	}
	record.PID = 456
	record.ProcessCreated = 789
	if err := writeWSLInstallRecord(record); err != nil {
		t.Fatal(err)
	}
	i.processActivity = func(pid int, created int64) (processActivityState, error) {
		if pid == 456 && created == 789 {
			return processActivityActive, nil
		}
		return processActivityUnknown, errors.New("unexpected process identity")
	}
	err = ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want Unknown while prior deployment is active", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("prior active deployment did not block a second installer: %v", runner.calls)
	}
}

func TestUnknownHistoryCanRecoverWhenRuntimeLaterBecomesUsable(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	record, err := newWSLInstallRecord(testTargetSID, "unknown")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLInstallRecord(record); err != nil {
		t.Fatal(err)
	}
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	runner.replies["features"] = []fakeWSLReply{featureReply("Enabled", "Enabled")}
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("reuse runtime that became usable after an unknown attempt: %v", err)
	}
	recovered, ok, err := readWSLInstallRecord()
	if err != nil || !ok || recovered.Stage != "runtime-recovered" {
		t.Fatalf("record=%+v ok=%v err=%v, want explicit runtime recovery", recovered, ok, err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("recovery started a second installer: %v", runner.calls)
	}
}

func TestCorruptHistoryBlocksInstallAndIsPreserved(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	path := wslInstallRecordPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("{not json")
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("error=%v calls=%v, want corruption to block all installers", err, runner.calls)
	}
	if data, readErr := os.ReadFile(path); readErr != nil || string(data) != string(corrupt) {
		t.Fatalf("corrupt recovery state was not preserved: data=%q err=%v", data, readErr)
	}
}

func TestUsableRuntimeIsReusedDespiteUnreadableHistory(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	path := wslInstallRecordPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("{not json")
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	runner.replies["features"] = []fakeWSLReply{featureReply("Enabled", "Enabled")}
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("reuse an already usable runtime despite an unreadable historical record: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(corrupt) {
		t.Fatalf("unreadable history was changed: data=%q err=%v", data, err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("reusing the current runtime started an installer: %v", runner.calls)
	}
}

func TestWingetRequiredArgumentsAndOptionalNoUpgrade(t *testing.T) {
	full := []byte("--id --exact --source --silent --accept-source-agreements --accept-package-agreements --disable-interactivity --verbose-logs --no-upgrade")
	flags, err := parseWingetInstallFlags(full)
	if err != nil || !flags.noUpgrade {
		t.Fatalf("parse supported options: flags=%+v err=%v", flags, err)
	}
	withoutOptional := []byte("--id --exact --source --silent --accept-source-agreements --accept-package-agreements --disable-interactivity --verbose-logs")
	flags, err = parseWingetInstallFlags(withoutOptional)
	if err != nil || flags.noUpgrade {
		t.Fatalf("optional --no-upgrade handling: flags=%+v err=%v", flags, err)
	}
	if _, err := parseWingetInstallFlags([]byte("--id --exact --source --silent")); err == nil {
		t.Fatal("missing required silent options were accepted")
	}
}

func TestDetectRemainsReadOnly(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	_ = Detect(context.Background())
	stateDir := WindowsStateDir()
	if _, err := os.Lstat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("Detect created or changed the FlashServer state directory %q: %v", stateDir, err)
	}
}

func TestWingetDiagnosticWriterRedactsSignedURLsAndTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "winget.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := &redactingWingetWriter{sink: &wingetLogSink{file: file}}
	input := []byte("download https://user:pass@example.invalid/pkg?sig=SIGNED&se=DATE X-Amz-Signature=AWS Authorization: Bearer ABC\n")
	if n, err := writer.Write(input[:31]); err != nil || n != 31 {
		t.Fatalf("first writer chunk: n=%d err=%v", n, err)
	}
	if n, err := writer.Write(input[31:]); err != nil || n != len(input)-31 {
		t.Fatalf("second writer chunk: n=%d err=%v", n, err)
	}
	writer.finish()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, secret := range []string{"user:pass", "SIGNED", "DATE", "X-Amz-Signature=AWS", "Bearer ABC"} {
		if strings.Contains(text, secret) {
			t.Errorf("diagnostic retained %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Fatalf("redaction marker missing: %s", text)
	}
}

func TestWingetDiagnosticWriterOmitsOversizedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "winget.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := &redactingWingetWriter{sink: &wingetLogSink{file: file}}
	input := []byte(strings.Repeat("x", maxWingetDiagnosticLine+1) + " token=LONGSECRET\n")
	if _, err := writer.Write(input); err != nil {
		t.Fatal(err)
	}
	writer.finish()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "LONGSECRET") || !strings.Contains(string(data), "line omitted") {
		t.Fatalf("oversized line was not safely omitted: %q", data)
	}
}

func TestWingetDiagnosticWriterRedactsUTF16Output(t *testing.T) {
	path := filepath.Join(t.TempDir(), "winget-utf16.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := &redactingWingetWriter{sink: &wingetLogSink{file: file}}
	input := []byte(utf16LEHelp("download https://user:pass@example.invalid/x?sig=UTF16SECRET\n"))
	for offset := 0; offset < len(input); {
		end := offset + 7
		if end > len(input) {
			end = len(input)
		}
		if _, err := writer.Write(input[offset:end]); err != nil {
			t.Fatal(err)
		}
		offset = end
	}
	writer.finish()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "UTF16SECRET") || !strings.Contains(string(data), "[REDACTED]") {
		t.Fatalf("UTF-16 diagnostic was not safely redacted: %q", data)
	}
}

func TestUnknownMachineGuardForOtherUserBlocksEvenWhenRuntimeIsReady(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "previous", TargetSID: "S-1-5-21-200", Stage: "unknown"}, true, nil
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want cross-user unknown state to block", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("cross-user unknown state started a second installer: %v", runner.calls)
	}
}

func TestActiveMachineGuardBlocksSameUserDespiteUsableRuntime(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "active", TargetSID: testTargetSID, Stage: "winget-running", PID: 123, ProcessCreated: 456}, true, nil
	}
	i.processActivity = func(pid int, created int64) (processActivityState, error) {
		if pid == 123 && created == 456 {
			return processActivityActive, nil
		}
		return processActivityUnknown, errors.New("unexpected process identity")
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want active machine operation to block", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("active operation started another installer: %v", runner.calls)
	}
}

func TestPreparedMachineGuardRecoversWhenRuntimeLaterBecomesUsable(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	runner.replies["features"] = []fakeWSLReply{featureReply("Enabled", "Enabled")}
	guard := wslInstallGuard{Version: wslInstallGuardVersion, RunID: "prepared", TargetSID: testTargetSID, Stage: "winget-prepared"}
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return guard, true, nil
	}
	i.writeMachineGuard = func(updated wslInstallGuard) error { guard = updated; return nil }
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("reuse runtime after prepared history: %v", err)
	}
	if guard.Stage != "runtime-recovered" {
		t.Fatalf("machine guard=%+v, want recorded runtime recovery", guard)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("recovered runtime started another installer: %v", runner.calls)
	}
}

func TestUnknownProcessActivityBlocksRecoveryEvenWhenRuntimeIsReady(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "unknown", TargetSID: testTargetSID, Stage: "unknown", PID: 123, ProcessCreated: 456}, true, nil
	}
	i.processActivity = func(int, int64) (processActivityState, error) {
		return processActivityUnknown, errors.New("access denied")
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || !strings.Contains(err.Error(), "cannot be verified") {
		t.Fatalf("error=%v, want unknown process state to block recovery", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("unknown process state started another installer: %v", runner.calls)
	}
}

func TestMissingProcessCreationTimeDoesNotBecomeInactive(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{{output: "Default Version: 2"}}
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "partial-identity", TargetSID: testTargetSID, Stage: "winget-running", PID: 123}, true, nil
	}
	i.processActivity = func(pid int, created int64) (processActivityState, error) {
		if pid == 123 && created == 0 {
			return processActivityUnknown, errors.New("process creation timestamp is missing")
		}
		return processActivityUnknown, errors.New("unexpected process identity")
	}
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || !strings.Contains(err.Error(), "cannot be verified") {
		t.Fatalf("error=%v, want incomplete process identity to remain Unknown", err)
	}
	if containsWSLCall(runner.calls, "winget") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("incomplete process identity started another installer: %v", runner.calls)
	}
}
