package setup

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

type fakeProcessExit struct{ code int }

func (e fakeProcessExit) Error() string { return fmt.Sprintf("fake exit code %d", e.code) }
func (e fakeProcessExit) ExitCode() int { return e.code }

type fakeWSLReply struct {
	output string
	err    error
	block  bool
	delay  time.Duration
}

type fakeWSLRunner struct {
	t                *testing.T
	replies          map[string][]fakeWSLReply
	calls            [][]string
	onCall           func(string, []string)
	lastFeatureReply *fakeWSLReply
	featureBatchOpen bool
}

func (f *fakeWSLRunner) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	key := fakeWSLCommandKey(name, args)
	if f.onCall != nil {
		f.onCall(key, args)
	}
	feature := fakeWSLFeatureName(name, args)
	queueKey := key
	useCachedFeature := false
	startFeatureBatch := false
	finishFeatureBatch := false
	if feature != "" {
		specializedKey := "feature-query:" + feature
		if len(f.replies[specializedKey]) > 0 {
			queueKey = specializedKey
		} else if strings.EqualFold(feature, wslFeatures[0]) {
			if f.featureBatchOpen && f.lastFeatureReply != nil {
				useCachedFeature = true
			} else if len(f.replies["features"]) > 0 {
				queueKey = "features"
				startFeatureBatch = true
			} else if f.lastFeatureReply != nil {
				useCachedFeature = true
				startFeatureBatch = true
			}
		} else if strings.EqualFold(feature, wslFeatures[1]) && f.featureBatchOpen && f.lastFeatureReply != nil {
			useCachedFeature = true
			finishFeatureBatch = true
		} else {
			queueKey = "features"
		}
	}
	queue := f.replies[queueKey]
	if len(queue) == 0 && feature != "" && f.lastFeatureReply != nil && !useCachedFeature {
		useCachedFeature = true
	}
	if len(queue) == 0 && !useCachedFeature {
		if key == "wsl-appx" {
			return []byte("[]"), nil
		}
		return nil, fmt.Errorf("unexpected fake command: %s", key)
	}
	var reply fakeWSLReply
	if useCachedFeature {
		reply = *f.lastFeatureReply
	} else {
		reply = queue[0]
		f.replies[queueKey] = queue[1:]
		if feature != "" && queueKey == "features" && strings.EqualFold(feature, wslFeatures[0]) {
			batch := reply
			f.lastFeatureReply = &batch
			f.featureBatchOpen = true
		}
	}
	if startFeatureBatch {
		f.featureBatchOpen = true
	}
	if finishFeatureBatch {
		f.featureBatchOpen = false
	}
	if feature != "" {
		reply.output = projectFakeFeatureReply(reply.output, feature)
	}
	if reply.block {
		<-ctx.Done()
		return []byte(reply.output), ctx.Err()
	}
	if reply.delay > 0 {
		timer := time.NewTimer(reply.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return []byte(reply.output), ctx.Err()
		case <-timer.C:
		}
	}
	return []byte(reply.output), reply.err
}

func fakeWSLCommandKey(name string, args []string) string {
	base := strings.ToLower(filepath.Base(name))
	if base == "powershell.exe" {
		joined := strings.ToLower(strings.Join(args, " "))
		switch {
		case strings.Contains(joined, "get-windowsoptionalfeature"):
			return "features"
		case strings.Contains(joined, "select-object distributionname,basepath"):
			return "features"
		case strings.Contains(joined, "get-childitem 'hkcu:\\software\\microsoft\\windows\\currentversion\\lxss'"):
			return "features"
		case strings.Contains(joined, "microsoft.desktopappinstaller"):
			return "winget-entry"
		case strings.Contains(joined, "microsoftcorporationii.windows-subsystem-for-linux") || strings.Contains(joined, "microsoftcorporationii.windowssubsystemforlinux"):
			return "wsl-appx"
		default:
			return "powershell " + joined
		}
	}
	if base == "dism.exe" {
		return "dism " + strings.Join(args, " ")
	}
	if base == "winget.exe" || base == "winget" {
		return "winget " + strings.Join(args, " ")
	}
	return "wsl " + strings.Join(args, " ")
}

func fakeWSLFeatureName(name string, args []string) string {
	if !strings.EqualFold(filepath.Base(name), "powershell.exe") {
		return ""
	}
	joined := strings.ToLower(strings.Join(args, " "))
	if !strings.Contains(joined, "get-windowsoptionalfeature") {
		return ""
	}
	for _, feature := range wslFeatures {
		if strings.Contains(joined, strings.ToLower(feature)) {
			return feature
		}
	}
	return ""
}

func projectFakeFeatureReply(output, feature string) string {
	for _, line := range strings.Split(output, "\n") {
		name, _, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.EqualFold(strings.TrimSpace(name), feature) {
			return line + "\n"
		}
	}
	return output
}

func (f *fakeWSLRunner) add(key string, replies ...fakeWSLReply) {
	f.replies[key] = append(f.replies[key], replies...)
}

func failedProbe() []fakeWSLReply {
	return []fakeWSLReply{{err: fakeProcessExit{code: 1}}}
}

func featureReply(wslState, vmState string) fakeWSLReply {
	return fakeWSLReply{output: "Microsoft-Windows-Subsystem-Linux=" + wslState + "\nVirtualMachinePlatform=" + vmState + "\n"}
}

func standardHelp(withWeb bool) fakeWSLReply {
	text := "Usage: wsl.exe [--install] [--no-distribution]"
	if withWeb {
		text += " [--web-download]"
	}
	return fakeWSLReply{output: text}
}

func utf16LEHelp(text string) string {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 2*len(units))
	for n, unit := range units {
		binary.LittleEndian.PutUint16(out[2*n:], unit)
	}
	return string(out)
}

func testWSLPolicy() wslPolicy {
	return wslPolicy{
		commandTimeout:        time.Second,
		componentQueryTimeout: time.Second,
		componentQueryRetries: 1,
		installTimeout:        time.Second,
		wingetTimeout:         time.Second,
		verifyTimeout:         0,
		pollInterval:          time.Millisecond,
		featureTimeout:        time.Second,
	}
}

func newFakeInstaller(t *testing.T, runner *fakeWSLRunner) *installer {
	t.Helper()
	appData := os.Getenv("LOCALAPPDATA")
	profile := os.Getenv("USERPROFILE")
	if profile == "" {
		profile, _ = os.UserHomeDir()
	}
	defaultAppData := filepath.Join(profile, "AppData", "Local")
	if appData == "" || strings.EqualFold(filepath.Clean(appData), filepath.Clean(defaultAppData)) {
		t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	}
	previous := diag
	diag = io.Discard
	t.Cleanup(func() { diag = previous })
	var machineGuard wslInstallGuard
	var hasMachineGuard bool
	return &installer{
		env:    Env{OS: "windows", Arch: "amd64"},
		opts:   Options{},
		out:    io.Discard,
		runner: runner.run,
		identity: func() (string, string, error) {
			return "S-1-5-21-100", "S-1-5-21-100", nil
		},
		processActivity: func(int, int64) (processActivityState, error) { return processActivityInactive, nil },
		readMachineGuard: func() (wslInstallGuard, bool, error) {
			return machineGuard, hasMachineGuard, nil
		},
		writeMachineGuard: func(guard wslInstallGuard) error {
			machineGuard = guard
			hasMachineGuard = true
			return nil
		},
	}
}

func TestExistingProductDistroReuseCannotBypassMachineWSLGuard(t *testing.T) {
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{
		"wsl --status":       {{output: "Default Version: 2"}},
		"wsl --list --quiet": {{output: "flashserver_ubuntu\n"}},
	}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	i.readMachineGuard = func() (wslInstallGuard, bool, error) {
		return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "other-user", TargetSID: "S-1-5-21-200", Stage: "unknown"}, true, nil
	}
	reused, err := checkExistingProductDistroAfterHistory(context.Background(), Options{Distro: "flashserver_ubuntu"}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || reused {
		t.Fatalf("reused=%v error=%v; want the machine transaction to block reuse", reused, err)
	}
	if len(runner.calls) != 1 || !strings.Contains(fakeWSLCommandKey(runner.calls[0][0], runner.calls[0][1:]), "wsl --status") {
		t.Fatalf("machine guard did not run before distro registration or Guest probes: %v", runner.calls)
	}
}

func TestEnsureWSLReusesRuntimeWithoutDistribution(t *testing.T) {
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{
		"wsl --status": {{output: "Default Version: 2"}},
		"features":     {featureReply("Enabled", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("ensureWSL: %v", err)
	}
	if len(runner.calls) != 3 || !strings.Contains(fakeWSLCommandKey(runner.calls[1][0], runner.calls[1][1:]), "features") || !strings.Contains(fakeWSLCommandKey(runner.calls[2][0], runner.calls[2][1:]), "features") {
		t.Fatalf("commands=%v, want the runtime probe followed by one query per WSL2 component", runner.calls)
	}
}

func TestLegacyKeepaliveSelectsAndMigratesPreMarkerUbuntu(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	legacyDir := filepath.Join(localAppData, legacyWindowsStateDirName)
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	script := "Set sh = CreateObject(\"WScript.Shell\")\r\n" +
		"sh.Run \"wsl.exe -d Ubuntu -u root systemctl start flashserver\", 0, True\r\n" +
		"sh.Run \"wsl.exe -d Ubuntu -u root -e sleep infinity\", 0, False\r\n"
	if err := os.WriteFile(filepath.Join(legacyDir, "wsl-keepalive.vbs"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	resolved := resolveDistro(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{})
	if resolved.Distro != "Ubuntu" {
		t.Fatalf("resolved distro=%q, want pre-marker legacy Ubuntu", resolved.Distro)
	}
	if readDistroMarker() != "" {
		t.Fatal("legacy ownership lookup wrote a marker before registration checks")
	}
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatalf("migrate the proven legacy owner marker: %v", err)
	}
	if !strings.EqualFold(readDistroMarker(), "Ubuntu") {
		t.Fatal("legacy marker was not migrated")
	}
}

func importRecoveryFixture(t *testing.T, actualPath string) (*installer, *fakeWSLRunner, wslImportIntent) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{
		"features":             {{output: fmt.Sprintf(`{"DistributionName":"flashserver_ubuntu","BasePath":%q}`, actualPath)}},
		"wsl --list --verbose": {{output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2\n"}},
		"wsl --list --quiet":   {{output: "flashserver_ubuntu\n"}},
		"wsl -d flashserver_ubuntu -u root -- true": {{}},
	}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", actualPath)
	if err != nil {
		t.Fatal(err)
	}
	intent.Stage = "import-finished"
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	return i, runner, intent
}

func TestInterruptedUbuntuImportRecoversOnlyMatchingRegisteredPath(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, _, intent := importRecoveryFixture(t, target)
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err != nil || !recovered {
		t.Fatalf("recover interrupted import: recovered=%v err=%v", recovered, err)
	}
	if !strings.EqualFold(readDistroMarker(), "flashserver_ubuntu") {
		t.Fatal("recovery did not write the distro ownership marker")
	}
	if _, ok, err := readWSLImportIntent(); err != nil || ok {
		t.Fatalf("completed import intent remains: ok=%v err=%v", ok, err)
	}
	if _, err := os.Stat(wslImportIntentPath()); !os.IsNotExist(err) {
		t.Fatalf("expected intent %s to be cleared after marker commit, err=%v run=%s", wslImportIntentPath(), err, intent.RunID)
	}
}

func TestPreparedImportDoesNotAdoptAnAlreadyRegisteredDistro(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, _, intent := importRecoveryFixture(t, target)
	intent.Stage = "prepared"
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || recovered {
		t.Fatalf("recovered=%v err=%v; a distro registered before import start must not be adopted", recovered, err)
	}
	if readDistroMarker() != "" {
		t.Fatal("prepared import state assigned ownership to a pre-existing distro")
	}
	if _, ok, readErr := readWSLImportIntent(); readErr != nil || !ok {
		t.Fatalf("contradictory import record was not preserved: ok=%v err=%v", ok, readErr)
	}
}

func TestImportMarkerFailurePreservesRecoveryRecord(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, _, intent := importRecoveryFixture(t, target)
	i.writeDistroMarker = func(string) error { return errors.New("injected marker write failure") }
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || recovered {
		t.Fatalf("recovery=%v err=%v, want marker failure", recovered, err)
	}
	got, ok, readErr := readWSLImportIntent()
	if readErr != nil || !ok || got.RunID != intent.RunID {
		t.Fatalf("failed marker write lost recovery record: got=%+v ok=%v err=%v", got, ok, readErr)
	}
}

func TestImportedDistroMarkerFailureLeavesMachineAndUserRecoveryState(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, runner, intent := importRecoveryFixture(t, target)
	runner.replies["wsl --list --quiet"] = []fakeWSLReply{{output: "flashserver_ubuntu\n"}}
	i.writeDistroMarker = func(string) error { return errors.New("injected marker write failure") }
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		t.Fatal(err)
	}
	err := markAndVerifyOwnedWSLGuest(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil {
		t.Fatal("marker failure was not reported")
	}
	got, ok, readErr := readWSLImportIntent()
	if readErr != nil || !ok || got.RunID != intent.RunID {
		t.Fatalf("import record was not preserved after marker failure: got=%+v ok=%v err=%v", got, ok, readErr)
	}
	guard, hasGuard, err := readMachineWSLGuard(i)
	if err != nil || !hasGuard || guard.Stage != "ubuntu-import-finished" {
		t.Fatalf("machine import guard=%+v exists=%v err=%v; want unresolved guard", guard, hasGuard, err)
	}
}

func TestImportPreparationFailureDoesNotPersistImportIntent(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.prepareLocation = func(string) error { return errors.New("injected preparation failure") }
	rootfs := filepath.Join(t.TempDir(), "rootfs.tar.xz")
	if err := os.WriteFile(rootfs, []byte("test rootfs"), 0600); err != nil {
		t.Fatal(err)
	}
	err := importDistroRootfs(context.Background(), Options{Distro: "flashserver_ubuntu", WSLDir: filepath.Join(t.TempDir(), "target"), DistroRootfs: rootfs}, i)
	if err == nil {
		t.Fatal("expected import preparation error")
	}
	if _, ok, readErr := readWSLImportIntent(); readErr != nil || ok {
		t.Fatalf("pre-import failure persisted import intent: ok=%v err=%v", ok, readErr)
	}
	if containsWSLCall(runner.calls, "--import") {
		t.Fatalf("preparation failure started WSL import: %v", runner.calls)
	}
}

func TestMismatchedImportedBasePathIsNotAdopted(t *testing.T) {
	expected := filepath.Join(t.TempDir(), "expected-target")
	actual := filepath.Join(t.TempDir(), "other-target")
	i, runner, _ := importRecoveryFixture(t, expected)
	runner.replies["features"] = []fakeWSLReply{{output: fmt.Sprintf(`{"DistributionName":"flashserver_ubuntu","BasePath":%q}`, actual)}}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || recovered {
		t.Fatalf("recovery=%v err=%v, want mismatched BasePath to remain unknown", recovered, err)
	}
	if readDistroMarker() != "" {
		t.Fatal("mismatched existing distro was assigned to FlashServer")
	}
}

func TestPendingUnregisteredImportWithDataBlocksSecondImport(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	target := filepath.Join(t.TempDir(), "wsl-target")
	if err := os.MkdirAll(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", target)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	intent.Stage = "import-starting"
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	err = ensureDistro(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("ensureDistro error=%v, want unresolved import to block retry", err)
	}
	if containsWSLCall(runner.calls, "--import") {
		t.Fatalf("pending import triggered a second import: %v", runner.calls)
	}
	if _, ok, err := readWSLImportIntent(); err != nil || !ok {
		t.Fatalf("partial import record was not preserved: ok=%v err=%v", ok, err)
	}
}

func TestStartingUnregisteredImportWithEmptyTargetCanBeRetried(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	target := filepath.Join(t.TempDir(), "wsl-target")
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", target)
	if err != nil {
		t.Fatal(err)
	}
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		t.Fatal(err)
	}
	intent.Stage = "import-starting"
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err != nil || recovered {
		t.Fatalf("recovered=%v err=%v; a killed import with an untouched target must be clearable", recovered, err)
	}
	if _, ok, err := readWSLImportIntent(); err != nil || ok {
		t.Fatalf("safe import-starting record remains: ok=%v err=%v", ok, err)
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil || !ok || guard.Stage != "wsl-runtime-ready" {
		t.Fatalf("guard not cleared safely: ok=%v guard=%+v err=%v", ok, guard, err)
	}
}

func TestPreparedUnregisteredImportWithEmptyTargetCanBeRetried(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	target := filepath.Join(t.TempDir(), "wsl-target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", target)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		t.Fatal(err)
	}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err != nil || recovered {
		t.Fatalf("recovered=%v err=%v; empty prepared target should be cleared for safe retry", recovered, err)
	}
	if _, ok, err := readWSLImportIntent(); err != nil || ok {
		t.Fatalf("safe prepared record remains: ok=%v err=%v", ok, err)
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 0 {
		t.Fatalf("target changed during safe recovery: entries=%v err=%v", entries, err)
	}
}

func TestPreparedMachineGuardProvesImportCommandWasNotStarted(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	target := filepath.Join(t.TempDir(), "wsl-target")
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", target)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		t.Fatal(err)
	}
	intent.Stage = "import-starting"
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	err = checkMachineWSLHistory(context.Background(), Options{Distro: "flashserver_ubuntu"}, i, testWSLPolicy(), testTargetSID, wslProbeResult{})
	if err != nil {
		t.Fatalf("reconcile start intent against prepared guard: %v", err)
	}
	if _, ok, err := readWSLImportIntent(); err != nil || ok {
		t.Fatalf("proven unstarted import record remains: ok=%v err=%v", ok, err)
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil || !ok || guard.Stage != "wsl-runtime-ready" {
		t.Fatalf("guard=%+v ok=%v err=%v; expected runtime-ready after no-effect recovery", guard, ok, err)
	}
	if containsWSLCall(runner.calls, "--import") {
		t.Fatalf("recovery started an import: %v", runner.calls)
	}
}

func TestPreparedUnregisteredImportWithDataRemainsUnknown(t *testing.T) {
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "LocalAppData"))
	runner := &fakeWSLRunner{t: t, replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	target := filepath.Join(t.TempDir(), "wsl-target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(target, "do-not-delete")
	if err := os.WriteFile(sentinel, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	intent, err := newWSLImportIntent(testTargetSID, "flashserver_ubuntu", target)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLImportIntent(intent); err != nil {
		t.Fatal(err)
	}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || recovered {
		t.Fatalf("recovered=%v err=%v; non-empty unregistered target must remain Unknown", recovered, err)
	}
	if data, readErr := os.ReadFile(sentinel); readErr != nil || string(data) != "user data" {
		t.Fatalf("recovery changed target data: data=%q err=%v", data, readErr)
	}
	if _, ok, readErr := readWSLImportIntent(); readErr != nil || !ok {
		t.Fatalf("unresolved import record was removed: ok=%v err=%v", ok, readErr)
	}
}

func TestGuestProbeFailurePreservesImportRecoveryRecord(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, runner, intent := importRecoveryFixture(t, target)
	runner.replies["wsl -d flashserver_ubuntu -u root -- true"] = []fakeWSLReply{{err: errors.New("injected guest failure")}}
	recovered, err := recoverInterruptedDistroImport(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if err == nil || recovered {
		t.Fatalf("recovered=%v err=%v; Guest failure must block ownership", recovered, err)
	}
	if readDistroMarker() != "" {
		t.Fatal("Guest failure wrote an ownership marker")
	}
	got, ok, readErr := readWSLImportIntent()
	if readErr != nil || !ok || got.RunID != intent.RunID {
		t.Fatalf("Guest failure did not preserve import record: got=%+v ok=%v err=%v", got, ok, readErr)
	}
}

func TestMarkedDistroRecoversMachineGuardAfterImportIntentWasCleared(t *testing.T) {
	target := filepath.Join(t.TempDir(), "wsl-target")
	i, _, intent := importRecoveryFixture(t, target)
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		t.Fatal(err)
	}
	if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
		t.Fatal(err)
	}
	if err := clearWSLImportIntent(intent.RunID); err != nil {
		t.Fatal(err)
	}
	err := checkMachineWSLHistory(context.Background(), Options{Distro: "flashserver_ubuntu"}, i, testWSLPolicy(), testTargetSID, wslProbeResult{ready: true})
	if err != nil {
		t.Fatalf("recover machine guard from verified marked distro: %v", err)
	}
	guard, ok, err := readMachineWSLGuard(i)
	if err != nil || !ok || guard.Stage != "ubuntu-ready" {
		t.Fatalf("guard=%+v ok=%v err=%v; expected ubuntu-ready", guard, ok, err)
	}
}

func TestLocalPayloadContinuesToWSLPreparationWhenRuntimeMissing(t *testing.T) {
	payloadDir := filepath.Join(t.TempDir(), "local payload with spaces")
	if err := os.MkdirAll(payloadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flashcli-linux-amd64", "flashserver-linux-amd64"} {
		if err := os.WriteFile(filepath.Join(payloadDir, name), []byte("local"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{BinDir: payloadDir, Backend: "wsl"}
	if err := CheckAssets(Env{OS: "windows", Arch: "amd64"}, opts, io.Discard); err != nil {
		t.Fatalf("check local payload: %v", err)
	}

	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{failedProbe()[0], {output: "ready"}, {output: "ready"}}
	runner.replies["wsl --list --quiet"] = failedProbe()
	runner.replies["wsl --help"] = []fakeWSLReply{standardHelp(true)}
	runner.replies["features"] = []fakeWSLReply{featureReply("Disabled", "Enabled"), featureReply("Disabled", "Enabled"), featureReply("Disabled", "Enabled")}
	runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, healthyWSLAppxReply(testTargetSID), healthyWSLAppxReply(testTargetSID)}
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 320, processCreated: 450, startedAt: time.Now()}
	}
	i.opts = opts
	if err := ensureWSLWithPolicy(context.Background(), opts, i, testWSLPolicy()); err != nil {
		t.Fatalf("prepare WSL after validating local payload: %v", err)
	}
	if containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("the Store package was already installed, but the official package installer ran: %v", runner.calls)
	}
}

func TestEnsureWSLUsesEmptyListAsRuntimeReady(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": {{output: ""}},
		"features":           {featureReply("Enabled", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("ensureWSL: %v", err)
	}
	if len(runner.calls) != 4 {
		t.Fatalf("commands=%v, want status, list, and WSL2 component probes", runner.calls)
	}
}

func TestWSLDryRunDoesNotProbeOrPersistState(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	if err := ensureWSLWithPolicy(context.Background(), Options{DryRun: true}, i, testWSLPolicy()); err != nil {
		t.Fatalf("dry-run WSL plan: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("dry-run invoked external commands: %v", runner.calls)
	}
	if _, ok, err := readWSLInstallRecord(); err != nil || ok {
		t.Fatalf("dry-run wrote an install record: ok=%v err=%v", ok, err)
	}
}

func TestRunDryRunDoesNotResolveOrWriteDistroState(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{Backend: "wsl", DryRun: true}, io.Discard)
	if err != nil {
		t.Fatalf("dry-run setup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, windowsStateDirName)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created WSL state directory: stat err=%v", err)
	}
}

func TestEnsureDistroRefusesUnownedRegisteredDistribution(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet": {{output: "Ubuntu\n"}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureDistro(context.Background(), Options{Distro: "Ubuntu"}, i)
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want an ownership conflict", err)
	}
	for _, call := range runner.calls {
		joined := strings.ToLower(strings.Join(call, " "))
		if strings.Contains(joined, "--terminate") || strings.Contains(joined, "--unregister") || strings.Contains(joined, "--import") || strings.Contains(joined, "-d ubuntu") {
			t.Fatalf("unowned distribution was started or modified: %v", runner.calls)
		}
	}
}

func TestExistingProductDistroWithUnavailableRegistrationListStops(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"wsl --list --quiet": failedProbe()}}
	i := newFakeInstaller(t, runner)
	reused, err := checkExistingProductDistro(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if !errors.Is(err, ErrWSLUnknown) || reused {
		t.Fatalf("reused=%v error=%v, want unknown without touching the recorded target", reused, err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("registration query failure started another WSL command: %v", runner.calls)
	}
}

func TestOwnedDistributionGuestRequiresExactNameWSL2AndProbe(t *testing.T) {
	for _, tc := range []struct {
		name       string
		list       string
		guestErr   error
		want       error
		guestProbe bool
	}{
		{name: "wsl1", list: "NAME STATE VERSION\nflashserver_ubuntu Stopped 1\n", want: ErrWSLUnsupported},
		{name: "prefix collision", list: "NAME STATE VERSION\nUbuntu-22.04 Stopped 2\n", want: ErrWSLUnknown},
		{name: "guest unavailable", list: "NAME STATE VERSION\nflashserver_ubuntu Stopped 2\n", guestErr: fakeProcessExit{code: 1}, want: ErrWSLUnknown, guestProbe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
				t.Fatal(err)
			}
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --list --verbose":                      {{output: tc.list}},
				"wsl -d flashserver_ubuntu -u root -- true": {{err: tc.guestErr}},
			}}
			i := newFakeInstaller(t, runner)
			err := verifyOwnedWSLGuest(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
			if !errors.Is(err, tc.want) {
				t.Fatalf("verifyOwnedWSLGuest error=%v, want %v", err, tc.want)
			}
			if containsWSLCall(runner.calls, "-u root -- true") != tc.guestProbe {
				t.Fatalf("guest probe calls=%v, want probe=%v", runner.calls, tc.guestProbe)
			}
		})
	}
}

func TestDistroMarkerConflictDoesNotReplaceExistingOwner(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatal(err)
	}
	if err := writeDistroMarker("flashserver_ubuntu"); err == nil {
		t.Fatal("conflicting ownership marker was overwritten")
	}
	data, err := os.ReadFile(filepath.Join(base, windowsStateDirName, "distro.txt"))
	if err != nil || string(data) != "Ubuntu\n" {
		t.Fatalf("existing ownership marker changed: data=%q err=%v", data, err)
	}
}

func TestEnsureDistroDoesNotCreateSecondTargetUnderSingleOwnershipMarker(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{output: ""}}}}
	i := newFakeInstaller(t, runner)
	err := ensureDistro(context.Background(), Options{Distro: "flashserver_ubuntu"}, i)
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want conflicting product target to stop", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("second target invoked WSL installation commands: %v", runner.calls)
	}
	data, err := os.ReadFile(filepath.Join(base, windowsStateDirName, "distro.txt"))
	if err != nil || string(data) != "Ubuntu\n" {
		t.Fatalf("original ownership record changed: data=%q err=%v", data, err)
	}
}

func TestHelpExitOneStillParsesChineseUTF16Help(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --help": {{output: utf16LEHelp("适用命令:\n命令 --install 安装 WSL\n命令 --update 更新 WSL\n命令 --status 查看状态\n命令 --help 显示帮助\n"), err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	options, err := queryWSLInstallOptions(context.Background(), i, testWSLPolicy().commandTimeout)
	if err != nil {
		t.Fatalf("parse valid help with exit code 1: %v", err)
	}
	if !options.install || options.noDistribution || options.webDownload {
		t.Fatalf("parsed unsupported options from legacy help: %+v", options)
	}
}

func TestStoreChannelDoesNotDependOnWSLHelpCapabilities(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --status"] = []fakeWSLReply{failedProbe()[0], {output: "Default Version: 2"}, {output: "Default Version: 2"}}
	runner.replies["wsl --list --quiet"] = failedProbe()
	runner.replies["wsl --help"] = []fakeWSLReply{legacyVMwareHelpReply()}
	runner.replies["features"] = []fakeWSLReply{featureReply("Disabled", "Enabled"), featureReply("Disabled", "Enabled"), featureReply("Disabled", "Enabled")}
	runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, healthyWSLAppxReply(testTargetSID), healthyWSLAppxReply(testTargetSID)}
	var installCalls int
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		installCalls++
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 321, processCreated: 451, startedAt: time.Now()}
	}
	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("Store channel must proceed independently of old WSL help: %v", err)
	}
	if installCalls != 1 || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("modern CLI did not use the Store package channel exactly once: installCalls=%d calls=%v", installCalls, runner.calls)
	}
	if containsWSLCall(runner.calls, "wsl --help") {
		t.Fatalf("Store path queried unrelated WSL help capabilities: %v", runner.calls)
	}
}

func legacyVMwareHelpReply() fakeWSLReply {
	return fakeWSLReply{
		output: "--install\n--update\n--status\n--help\n",
		err:    fakeProcessExit{code: 1},
	}
}

func repeatedFeatureReply(wslState, vmState string, count int) []fakeWSLReply {
	replies := make([]fakeWSLReply, count)
	for n := range replies {
		replies[n] = featureReply(wslState, vmState)
	}
	return replies
}

func recordRouteEvents(runner *fakeWSLRunner) *[]string {
	events := make([]string, 0, 32)
	runner.onCall = func(key string, _ []string) { events = append(events, key) }
	return &events
}

func eventPosition(events []string, want string) int {
	for n, event := range events {
		if event == want {
			return n
		}
	}
	return -1
}

func eventPositionAfter(events []string, want string, after int) int {
	for n := after + 1; n < len(events); n++ {
		if events[n] == want {
			return n
		}
	}
	return -1
}

func TestEnsureWSLPrioritizesStoreWithLegacyHelp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wslFeature    string
		vmFeature     string
		featureReads  int
		statusReplies []fakeWSLReply
		listReplies   []fakeWSLReply
		wantReboot    bool
	}{
		{
			name:          "both components disabled",
			wslFeature:    "Disabled",
			vmFeature:     "Disabled",
			featureReads:  4,
			statusReplies: []fakeWSLReply{failedProbe()[0], failedProbe()[0], failedProbe()[0]},
			listReplies:   []fakeWSLReply{failedProbe()[0], failedProbe()[0], failedProbe()[0]},
			wantReboot:    true,
		},
		{
			name:          "both components enabled and list probe succeeds",
			wslFeature:    "Enabled",
			vmFeature:     "Enabled",
			featureReads:  3,
			statusReplies: []fakeWSLReply{failedProbe()[0], {err: context.DeadlineExceeded}, {err: context.DeadlineExceeded}},
			listReplies:   []fakeWSLReply{failedProbe()[0], {output: "CLI is ready"}, {output: "CLI is ready"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i, runner, _ := newWingetFixture(t)
			runner.replies["wsl --help"] = []fakeWSLReply{legacyVMwareHelpReply()}
			runner.replies["features"] = repeatedFeatureReply(tc.wslFeature, tc.vmFeature, tc.featureReads)
			runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, emptyUserInfoWSLAppxReply(testTargetSID), emptyUserInfoWSLAppxReply(testTargetSID)}
			runner.replies["wsl --status"] = tc.statusReplies
			runner.replies["wsl --list --quiet"] = tc.listReplies
			if tc.wantReboot {
				runner.replies["dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart"] = []fakeWSLReply{{}}
			}
			events := recordRouteEvents(runner)
			var wingetStarts int
			i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
				wingetStarts++
				*events = append(*events, "winget-store-install")
				return childProcessResult{started: true, finished: true, exitCode: 0, pid: 610, processCreated: 700, startedAt: time.Now()}
			}

			err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
			if tc.wantReboot {
				if !errors.Is(err, ErrRebootRequired) {
					t.Fatalf("error=%v, want component preparation and restart after Store success", err)
				}
			} else if err != nil {
				t.Fatalf("ensureWSLWithPolicy: %v", err)
			}
			wingetPos := eventPosition(*events, "winget-store-install")
			if wingetStarts != 1 || wingetPos < 0 {
				t.Fatalf("WinGet install calls=%d events=%v, want exactly one Store install", wingetStarts, *events)
			}
			if postcheckPos := eventPositionAfter(*events, "wsl-appx", wingetPos); postcheckPos < 0 {
				t.Fatalf("target-user package verification did not follow the WinGet process: events=%v", *events)
			}
			if helpPos := eventPosition(*events, "wsl --help"); helpPos >= 0 {
				t.Fatalf("WSL help capability gated the Store channel: events=%v", *events)
			}
			if tc.wantReboot {
				dismPos := eventPosition(*events, "dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart")
				if dismPos <= wingetPos {
					t.Fatalf("component preparation happened before WinGet succeeded: events=%v", *events)
				}
			} else if containsWSLCall(runner.calls, "dism.exe") {
				t.Fatalf("enabled components were modified: events=%v", *events)
			}
			if containsWSLCall(runner.calls, "--update") || containsWSLCall(runner.calls, "wsl --install") {
				t.Fatalf("legacy WSL installer ran despite successful Store routing: events=%v", *events)
			}
			assertNoBareWSLInstall(t, runner.calls)
		})
	}
}

func TestEnsureWSLAllowsOfficialFallbackOnlyWhenWinGetCannotStart(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       append(failedProbe(), failedProbe()...),
		"wsl --list --quiet": append(failedProbe(), failedProbe()...),
		"wsl --help":         {legacyVMwareHelpReply()},
		"features":           repeatedFeatureReply("Disabled", "Enabled", 2),
	}}
	i := newFakeInstaller(t, runner)
	events := recordRouteEvents(runner)
	var wingetStarts int
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		wingetStarts++
		return childProcessResult{}
	}
	runner.replies["dism /online /enable-feature /featurename:Microsoft-Windows-Subsystem-Linux /all /norestart"] = []fakeWSLReply{{}}

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want safe official fallback to prepare the disabled feature", err)
	}
	if wingetStarts != 0 {
		t.Fatalf("WinGet was reported started despite failed trusted-entry preflight: events=%v", *events)
	}
	wingetProbePos := eventPosition(*events, "winget-entry")
	helpPos := eventPosition(*events, "wsl --help")
	dismPos := eventPosition(*events, "dism /online /enable-feature /featurename:Microsoft-Windows-Subsystem-Linux /all /norestart")
	if wingetProbePos < 0 || helpPos <= wingetProbePos || dismPos <= helpPos {
		t.Fatalf("official compatibility capability check did not precede its component change: events=%v", *events)
	}
	assertNoBareWSLInstall(t, runner.calls)
	if containsWSLCall(runner.calls, "--update") {
		t.Fatalf("compatibility path started interactive update: events=%v", *events)
	}
}

func TestEnsureWSLStartedWinGetNeverStartsSecondInstaller(t *testing.T) {
	for _, tc := range []struct {
		name       string
		want       error
		configure  func(context.Context, context.CancelFunc) childProcessResult
		postcheck  bool
		shortLimit bool
	}{
		{
			name: "timeout",
			want: ErrWSLTimeout,
			configure: func(ctx context.Context, _ context.CancelFunc) childProcessResult {
				<-ctx.Done()
				return childProcessResult{started: true, pid: 621, processCreated: 701, startedAt: time.Now()}
			},
			shortLimit: true,
		},
		{
			name: "nonzero exit",
			want: ErrWSLUnknown,
			configure: func(context.Context, context.CancelFunc) childProcessResult {
				return childProcessResult{started: true, finished: true, exitCode: 19, exitErr: fakeProcessExit{code: 19}, pid: 622, processCreated: 702, startedAt: time.Now()}
			},
		},
		{
			name: "user cancellation",
			want: context.Canceled,
			configure: func(_ context.Context, cancel context.CancelFunc) childProcessResult {
				cancel()
				return childProcessResult{started: true, pid: 623, processCreated: 703, startedAt: time.Now()}
			},
		},
		{
			name: "exit zero but postcheck unknown",
			want: ErrWSLUnknown,
			configure: func(context.Context, context.CancelFunc) childProcessResult {
				return childProcessResult{started: true, finished: true, exitCode: 0, pid: 624, processCreated: 704, startedAt: time.Now()}
			},
			postcheck: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i, runner, _ := newWingetFixture(t)
			runner.replies["wsl --help"] = []fakeWSLReply{legacyVMwareHelpReply()}
			runner.replies["features"] = []fakeWSLReply{featureReply("Disabled", "Enabled"), featureReply("Enabled", "Enabled")}
			events := recordRouteEvents(runner)
			if tc.postcheck {
				runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, {output: "[]"}}
				runner.replies["wsl --status"] = append(failedProbe(), failedProbe()...)
				runner.replies["wsl --list --quiet"] = append(failedProbe(), failedProbe()...)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var starts int
			i.wingetRun = func(procCtx context.Context, _ string, _ []string, _ string) childProcessResult {
				starts++
				*events = append(*events, "winget-store-install")
				return tc.configure(procCtx, cancel)
			}
			policy := testWSLPolicy()
			if tc.shortLimit {
				policy.wingetTimeout = 5 * time.Millisecond
			}

			err := ensureWSLWithPolicy(ctx, Options{}, i, policy)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error=%v, want %v; events=%v", err, tc.want, *events)
			}
			if starts != 1 || eventPosition(*events, "winget-store-install") < 0 {
				t.Fatalf("WinGet starts=%d events=%v, want one started process", starts, *events)
			}
			if containsWSLCall(runner.calls, "dism.exe") || containsWSLCall(runner.calls, "--update") || containsWSLCall(runner.calls, "wsl --install") || eventPosition(*events, "wsl --help") >= 0 {
				t.Fatalf("a second installer or compatibility route started after WinGet: events=%v", *events)
			}
			assertNoBareWSLInstall(t, runner.calls)
		})
	}
}

func TestEnsureWSLRetriesWinGetForExplicitPreflightFailedHistory(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	runner.replies["wsl --help"] = []fakeWSLReply{legacyVMwareHelpReply()}
	runner.replies["features"] = repeatedFeatureReply("Enabled", "Enabled", 3)
	runner.replies["wsl-appx"] = []fakeWSLReply{{output: "[]"}, emptyUserInfoWSLAppxReply(testTargetSID), emptyUserInfoWSLAppxReply(testTargetSID)}
	runner.replies["wsl --status"] = []fakeWSLReply{failedProbe()[0], {output: "WSL CLI ready"}, {output: "WSL CLI ready"}}
	runner.replies["wsl --list --quiet"] = []fakeWSLReply{failedProbe()[0]}
	events := recordRouteEvents(runner)
	var guard wslInstallGuard
	guard, _ = machineGuardForTest(testTargetSID, "preflight-failed")
	i.readMachineGuard = func() (wslInstallGuard, bool, error) { return guard, true, nil }
	i.writeMachineGuard = func(next wslInstallGuard) error { guard = next; return nil }
	record, err := newWSLInstallRecord(testTargetSID, "preflight-failed")
	if err != nil {
		t.Fatal(err)
	}
	record.Detail = "prior trusted WinGet preflight failed before process start"
	if err := writeWSLInstallRecord(record); err != nil {
		t.Fatal(err)
	}
	var starts int
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		*events = append(*events, "winget-store-install")
		return childProcessResult{started: true, finished: true, exitCode: 0, pid: 625, processCreated: 705, startedAt: time.Now()}
	}

	if err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy()); err != nil {
		t.Fatalf("retry after explicit preflight-failed state: %v; events=%v", err, *events)
	}
	if starts != 1 || eventPosition(*events, "winget-store-install") < 0 {
		t.Fatalf("current trusted WinGet was not rechecked: starts=%d events=%v", starts, *events)
	}
	if eventPosition(*events, "wsl --help") >= 0 || containsWSLCall(runner.calls, "--update") || containsWSLCall(runner.calls, "wsl --install") {
		t.Fatalf("preflight history incorrectly forced the compatibility installer: events=%v", *events)
	}
}

func machineGuardForTest(targetSID, stage string) (wslInstallGuard, bool) {
	return wslInstallGuard{Version: wslInstallGuardVersion, RunID: "prior-run", TargetSID: targetSID, Stage: stage, UpdatedAt: time.Now().UTC()}, true
}

func TestLegacyHelpEnablesOnlyDisabledWindowsFeatures(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: utf16LEHelp("适用命令:\n  --install  安装 WSL\n"), err: fakeProcessExit{code: 1}}},
		"features":           repeatedFeatureReply("Disabled", "Enabled", 2),
		"dism /online /enable-feature /featurename:Microsoft-Windows-Subsystem-Linux /all /norestart": {{}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want reboot after enabling the missing feature", err)
	}
	if countWSLCall(runner.calls, "/enable-feature /featurename:") != 1 {
		t.Fatalf("DISM changed an unconfirmed or already enabled feature: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyHelpWithEnabledFeaturesDoesNotStartPotentiallyInteractiveUpdate(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       []fakeWSLReply{failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet": []fakeWSLReply{failedProbe()[0], failedProbe()[0]},
		"wsl --help":         {legacyVMwareHelpReply()},
		"features":           repeatedFeatureReply("Enabled", "Enabled", 2),
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnsupported) || !strings.Contains(err.Error(), "run `wsl.exe --update` manually") {
		t.Fatalf("error=%v, want manual update guidance without automatic execution", err)
	}
	if countWSLCall(runner.calls, "--update") != 0 {
		t.Fatalf("Setup started a potentially interactive update: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyHelpWithoutSafeUpdateStops(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: "--install\n--web-download\n--help\n"}},
		"features":           repeatedFeatureReply("Enabled", "Enabled", 2),
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnsupported) || !strings.Contains(err.Error(), "--no-distribution") {
		t.Fatalf("error=%v, want explicit unsupported CLI result", err)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyHelpEnablesBothMissingFeaturesBeforeReboot(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: "--install\n--help\n"}},
		"features":           repeatedFeatureReply("Disabled", "Disabled", 2),
		"dism /online /enable-feature /featurename:Microsoft-Windows-Subsystem-Linux /all /norestart": {{err: fakeProcessExit{code: 3010}}},
		"dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart":            {{}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want reboot after both feature changes", err)
	}
	if countWSLCall(runner.calls, "/enable-feature /featurename:") != 2 {
		t.Fatalf("did not enable both confirmed missing features: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyHelpWithUnknownFeatureStateStopsWithoutChanges(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: "--install\n--update\n--help\n"}},
		"features":           {{err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || !strings.Contains(err.Error(), "feature state") {
		t.Fatalf("error=%v, want unknown feature state", err)
	}
	if countWSLCall(runner.calls, "/Get-FeatureInfo") == 0 || containsWSLCall(runner.calls, "/enable-feature") || containsWSLCall(runner.calls, "--update") || containsWSLCall(runner.calls, "winget") {
		t.Fatalf("unconfirmed component state did not stop safely after read-only DISM fallback: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyHelpWithPendingFeatureStopsForReboot(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: "--install\n--help\n"}},
		"features":           {featureReply("EnablePending", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want reboot", err)
	}
	if containsWSLCall(runner.calls, "dism.exe") || containsWSLCall(runner.calls, "--update") {
		t.Fatalf("changed WSL while a Windows feature was pending: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestHelpFailureWithoutUsableOutputStops(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       []fakeWSLReply{failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet": []fakeWSLReply{failedProbe()[0], failedProbe()[0]},
		"wsl --help":         {{output: "无法读取命令 --install", err: fakeProcessExit{code: 1}}},
		"features":           repeatedFeatureReply("Enabled", "Enabled", 2),
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want unknown CLI capabilities", err)
	}
	if containsWSLCall(runner.calls, "dism.exe") || containsWSLCall(runner.calls, "--update") {
		t.Fatalf("continued after invalid help output: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestLegacyUpdateAdvertisedButInteractiveStopsWithoutTimeoutOrInstall(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       {failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet": {failedProbe()[0], failedProbe()[0]},
		"wsl --help":         {legacyVMwareHelpReply()},
		"features":           repeatedFeatureReply("Enabled", "Enabled", 2),
	}}
	i := newFakeInstaller(t, runner)
	policy := testWSLPolicy()
	policy.installTimeout = 5 * time.Millisecond
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	if !errors.Is(err, ErrWSLUnsupported) || !strings.Contains(err.Error(), "run `wsl.exe --update` manually") {
		t.Fatalf("error=%v, want clear manual update guidance", err)
	}
	if countWSLCall(runner.calls, "--update") != 0 {
		t.Fatalf("Setup launched an interactive update instead of stopping: %v", runner.calls)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestHelpCancellationStopsWithoutInstall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{block: true}},
		"features":           {featureReply("Enabled", "Enabled")},
	}}
	runner.onCall = func(key string, _ []string) {
		if key == "wsl --help" {
			cancel()
		}
	}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(ctx, Options{}, i, testWSLPolicy())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want cancellation", err)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestHelpTimeoutStopsWithoutInstall(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{block: true}},
		"features":           {featureReply("Enabled", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	policy := testWSLPolicy()
	policy.commandTimeout = 5 * time.Millisecond
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	if !errors.Is(err, ErrWSLTimeout) {
		t.Fatalf("error=%v, want help timeout", err)
	}
	assertNoBareWSLInstall(t, runner.calls)
}

func TestDefaultInstallTimeoutButRuntimeReadyDoesNotFallback(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {{output: "ready"}},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{block: true}},
	}}
	i := newFakeInstaller(t, runner)
	policy := testWSLPolicy()
	policy.installTimeout = 5 * time.Millisecond
	if err := ensureWSLOfficial(context.Background(), i, policy); err != nil {
		t.Fatalf("ensureWSL after timed out command: %v", err)
	}
	if containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("web fallback ran after runtime probe became ready: %v", runner.calls)
	}
}

func TestDefaultInstallTimeoutWithoutReadyRuntimeDoesNotStartSecondInstaller(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{block: true}},
	}}
	i := newFakeInstaller(t, runner)
	policy := testWSLPolicy()
	policy.installTimeout = 5 * time.Millisecond
	err := ensureWSLOfficial(context.Background(), i, policy)
	if !strings.Contains(err.Error(), "wsl --install --no-distribution") || !strings.Contains(err.Error(), "setup.log") {
		t.Fatalf("timeout error omitted command details or log reference: %v", err)
	}
	if !errors.Is(err, ErrWSLTimeout) {
		t.Fatalf("error=%v, want ErrWSLTimeout", err)
	}
	if containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("web fallback ran while default install completion was uncertain: %v", runner.calls)
	}
}

func TestWebDownloadFallbackRunsOnceAndSucceeds(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    append(failedProbe(), fakeWSLReply{output: "ready"}),
		"wsl --list --quiet":              failedProbe(),
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 1}}},
		"wsl --install --web-download --no-distribution": {{output: "downloaded"}},
	}}
	i := newFakeInstaller(t, runner)
	if err := ensureWSLOfficial(context.Background(), i, testWSLPolicy()); err != nil {
		t.Fatalf("ensureWSL fallback: %v", err)
	}
	if countWSLCall(runner.calls, "--install --web-download --no-distribution") != 1 {
		t.Fatalf("web fallback call count is not one: %v", runner.calls)
	}
}

func TestWebDownloadUnsupportedPreservesInstallFailure(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    append(failedProbe(), failedProbe()...),
		"wsl --list --quiet":              append(failedProbe(), failedProbe()...),
		"wsl --help":                      {standardHelp(false)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrWSLInstallFailed) {
		t.Fatalf("error=%v, want ErrWSLInstallFailed", err)
	}
	for _, want := range []string{"exit code 1", "web-download: not available", "setup.log"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
	if containsWSLCall(runner.calls, "--web-download") || containsWSLCall(runner.calls, "dism.exe") {
		t.Fatalf("unsupported fallback or unnecessary DISM ran: %v", runner.calls)
	}
}

func TestBothOnlinePathsFailPreservesBothAttemptResults(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 31}}},
		"wsl --install --web-download --no-distribution": {{err: fakeProcessExit{code: 42}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrWSLInstallFailed) {
		t.Fatalf("error=%v, want ErrWSLInstallFailed", err)
	}
	for _, want := range []string{"exit code 31", "exit code 42", "setup.log"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
	if countWSLCall(runner.calls, "--install --no-distribution") != 1 || countWSLCall(runner.calls, "--install --web-download --no-distribution") != 1 {
		t.Fatalf("online paths were not bounded to one attempt each: %v", runner.calls)
	}
}

func TestUnknownFeatureStateSkipsAutomaticDISM(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {{err: fakeProcessExit{code: 1}}, {err: fakeProcessExit{code: 1}}, {err: fakeProcessExit{code: 1}}},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 1}}},
		"wsl --install --web-download --no-distribution": {{err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) {
		t.Fatalf("error=%v, want ErrWSLUnknown when the component state cannot be confirmed", err)
	}
	if countWSLCall(runner.calls, "/Get-FeatureInfo") == 0 || containsWSLCall(runner.calls, "/enable-feature") || containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "winget") {
		t.Fatalf("the feature query did not stop safely after read-only DISM fallback: %v", runner.calls)
	}
}

func TestUnsupportedInstallOptionsStopBeforeDownloads(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {{output: "Usage: wsl.exe --list --verbose"}},
		"features":           {featureReply("Enabled", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnsupported) {
		t.Fatalf("error=%v, want ErrWSLUnsupported when wsl --help omits --install", err)
	}
	if containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("unsupported install options were invoked: %v", runner.calls)
	}
}

func TestPermissionFailureDoesNotRunWebFallback(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    append(failedProbe(), failedProbe()...),
		"wsl --list --quiet":              append(failedProbe(), failedProbe()...),
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 740}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrWSLPermission) {
		t.Fatalf("error=%v, want ErrWSLPermission", err)
	}
	if containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("web fallback ran after a permission failure: %v", runner.calls)
	}
}

func TestWSLInstall3010StopsForRebootWithoutFallback(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 3010}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want ErrRebootRequired", err)
	}
	if containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("setup continued into the online fallback after reboot result: err=%v calls=%v", err, runner.calls)
	}
}

func TestEnablePendingFeatureStopsForReboot(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       failedProbe(),
		"wsl --list --quiet": failedProbe(),
		"wsl --help":         {standardHelp(true)},
		"features":           {featureReply("Enable Pending", "Enabled")},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want ErrRebootRequired", err)
	}
	if containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "dism.exe") {
		t.Fatalf("installation continued while reboot was pending: %v", runner.calls)
	}
}

func TestFeatureBecomingPendingAfterDefaultInstallStopsWebFallback(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("EnablePending", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want ErrRebootRequired", err)
	}
	if containsWSLCall(runner.calls, "--web-download") {
		t.Fatalf("web fallback ran after a feature became restart-pending: %v", runner.calls)
	}
}

func TestDism3010StopsForRebootAndOnlyEnablesMissingFeature(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                    {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --list --quiet":              {failedProbe()[0], failedProbe()[0], failedProbe()[0]},
		"wsl --help":                      {standardHelp(true)},
		"features":                        {featureReply("Enabled", "Enabled"), featureReply("Enabled", "Enabled"), featureReply("Disabled", "Enabled")},
		"wsl --install --no-distribution": {{err: fakeProcessExit{code: 1}}},
		"wsl --install --web-download --no-distribution":                                              {{err: fakeProcessExit{code: 1}}},
		"dism /online /enable-feature /featurename:Microsoft-Windows-Subsystem-Linux /all /norestart": {{err: fakeProcessExit{code: 3010}}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLOfficial(context.Background(), i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("error=%v, want ErrRebootRequired", err)
	}
	if countWSLCall(runner.calls, "/enable-feature /featurename:") != 1 {
		t.Fatalf("DISM did not enable exactly the confirmed missing feature: %v", runner.calls)
	}
	for _, call := range runner.calls {
		joined := strings.Join(call, " ")
		if strings.Contains(strings.ToLower(joined), "dism.exe") && strings.Contains(joined, "VirtualMachinePlatform") {
			t.Fatalf("enabled a feature that was reported enabled: %v", runner.calls)
		}
	}
}

func TestUnsupportedArchitectureStopsBeforeExternalCommands(t *testing.T) {
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{}}
	i := newFakeInstaller(t, runner)
	i.env.Arch = "arm64"
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnsupported) {
		t.Fatalf("error=%v, want ErrWSLUnsupported", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("unsupported architecture ran commands: %v", runner.calls)
	}
}

func registrationReply(path string) fakeWSLReply {
	data, _ := json.Marshal(map[string]string{"DistributionName": "flashserver_ubuntu", "BasePath": path})
	return fakeWSLReply{output: string(data)}
}
func registrationReplyFor(name, path string) fakeWSLReply {
	data, _ := json.Marshal(map[string]string{"DistributionName": name, "BasePath": path})
	return fakeWSLReply{output: string(data)}
}

func TestSuggestedWSLDirReusesLegacyBasePath(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "legacy")
	target := filepath.Join(base, "suggested")
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"features": {registrationReplyFor("Ubuntu", source)},
	}}
	i := newFakeInstaller(t, runner)
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	i.out = &output
	err := moveDistro(context.Background(), Options{Distro: "Ubuntu", WSLDir: target, WSLDirDefault: true}, i)
	if err != nil || !strings.Contains(output.String(), source) || containsWSLCall(runner.calls, "--move") {
		t.Fatalf("err=%v output=%q calls=%v", err, output.String(), runner.calls)
	}
}

func TestInstallWSLGuestChainReusesLegacySuggestedPath(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	source := filepath.Join(t.TempDir(), "legacy")
	target := filepath.Join(t.TempDir(), "suggested")
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                  {{output: "Default Version: 2"}},
		"wsl --list --quiet":            {{output: "Ubuntu"}, {output: "Ubuntu"}},
		"wsl --list --verbose":          {{output: "NAME STATE VERSION\n* Ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* Ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* Ubuntu Stopped 2"}},
		"wsl -d Ubuntu -u root -- true": {{}, {}, {}},
		"features":                      {registrationReplyFor("Ubuntu", source)},
	}}
	i := newFakeInstaller(t, runner)
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	i.out = &out
	opts := Options{Distro: "Ubuntu", WSLDir: target, WSLDirDefault: true}
	if err := prepareWSLGuestForInstall(context.Background(), opts, i, &out, 8); err != nil {
		t.Fatalf("installWSL guest chain: %v; calls=%v", err, runner.calls)
	}
	if !strings.Contains(out.String(), "[2/8] Preparing Ubuntu ... ok") ||
		!strings.Contains(out.String(), source) || containsWSLCall(runner.calls, "--move") {
		t.Fatalf("output=%q calls=%v", out.String(), runner.calls)
	}
}

func TestVerifiedWSL2GuestSkipsUnavailableFeatureQueries(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":                              {{output: "Default Version: 2"}},
		"wsl --list --quiet":                        {{output: "flashserver_ubuntu"}},
		"wsl --list --verbose":                      {{output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}},
		"wsl -d flashserver_ubuntu -u root -- true": {{}},
	}}
	i := newFakeInstaller(t, runner)
	err := ensureWSLWithPolicy(context.Background(), Options{Distro: "flashserver_ubuntu"}, i, testWSLPolicy())
	if err != nil {
		t.Fatalf("verified Guest should not require PowerShell/DISM feature queries: %v; calls=%v", err, runner.calls)
	}
	for _, call := range runner.calls {
		key := fakeWSLCommandKey(call[0], call[1:])
		if key == "features" || strings.HasPrefix(key, "dism ") {
			t.Fatalf("unnecessary feature query: %v", runner.calls)
		}
	}
}

func TestExplicitWSLDirCleanHostListFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query fakeWSLReply
	}{
		{"WSL executable absent", fakeWSLReply{err: os.ErrNotExist}},
		{"Win10 no distributions", fakeWSLReply{output: "Windows Subsystem for Linux has no installed distributions.", err: fakeProcessExit{code: 1}}},
		{"WSL feature disabled", fakeWSLReply{output: "The WSL optional component is not enabled. Please enable it and try again. See https://aka.ms/wslinstall for details. Error: 0x8007007e", err: fakeProcessExit{code: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --list --quiet": {tc.query},
				"features":           {{output: "[]"}},
			}}
			i := newFakeInstaller(t, runner)
			opts := Options{Distro: "flashserver_ubuntu", WSLDir: filepath.Join(t.TempDir(), "other-drive")}
			if err := preflightWSLLocation(context.Background(), opts, i); err != nil {
				t.Fatalf("clean first install should reach provisioning: %v; calls=%v", err, runner.calls)
			}
			if i.targetSID != testTargetSID || containsWSLCall(runner.calls, "--install") {
				t.Fatalf("preflight changed host or skipped identity: calls=%v sid=%s", runner.calls, i.targetSID)
			}
		})
	}
}

func TestExplicitWSLDirListFailurePreservesExistingState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		setup    func(*testing.T, *installer)
		query    fakeWSLReply
		registry fakeWSLReply
	}{
		{"owned marker", func(t *testing.T, _ *installer) {
			if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
				t.Fatal(err)
			}
		}, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, fakeWSLReply{}},
		{"pending install", func(t *testing.T, _ *installer) {
			record, err := newWSLInstallRecord(testTargetSID, "winget-running")
			if err != nil {
				t.Fatal(err)
			}
			if err := writeWSLInstallRecord(record); err != nil {
				t.Fatal(err)
			}
		}, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, fakeWSLReply{}},
		{"machine guard", func(t *testing.T, i *installer) {
			if err := i.writeMachineGuard(wslInstallGuard{Stage: "winget-running"}); err != nil {
				t.Fatal(err)
			}
		}, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, fakeWSLReply{}},
		{"corrupt marker", func(t *testing.T, _ *installer) {
			if err := os.MkdirAll(WindowsStateDir(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(WindowsStatePath("distro.txt"), []byte("\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, fakeWSLReply{}},
		{"permission error", nil, fakeWSLReply{output: "Access is denied", err: fakeProcessExit{code: 5}}, fakeWSLReply{}},
		{"unknown failure", nil, fakeWSLReply{err: fakeProcessExit{code: 1}}, fakeWSLReply{}},
		{"registry denied", nil, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, fakeWSLReply{err: os.ErrPermission}},
		{"target registered", nil, fakeWSLReply{output: "no installed distributions", err: fakeProcessExit{code: 1}}, registrationReply(filepath.Join(t.TempDir(), "existing"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --list --quiet": {tc.query},
				"features":           {tc.registry},
			}}
			i := newFakeInstaller(t, runner)
			if tc.setup != nil {
				tc.setup(t, i)
			}
			opts := Options{Distro: "flashserver_ubuntu", WSLDir: filepath.Join(t.TempDir(), "requested")}
			if err := preflightWSLLocation(context.Background(), opts, i); !errors.Is(err, ErrWSLUnknown) {
				t.Fatalf("err=%v, want protected state; calls=%v", err, runner.calls)
			}
			if containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "--import") {
				t.Fatalf("started provisioning after uncertain state: %v", runner.calls)
			}
		})
	}
}

func TestKnownEmptyWSLListFailureMessages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
		code   int
		want   bool
	}{
		{"feature disabled", "The WSL optional component is not enabled. Please enable it and try again. Error: 0x8007007e", 1, true},
		{"windows subsystem optional component", "The Windows Subsystem for Linux optional component is not enabled. Please enable it and try again.", 1, true},
		{"requires optional component", "This application requires the Windows Subsystem for Linux Optional Component. The system may need to be restarted.", 1, true},
		{"generic optional component", "The optional component is not enabled. Please enable it and try again.", 1, true},
		{"no installed distributions", "Windows Subsystem for Linux has no installed distributions.", 1, true},
		{"access denied", "Access is denied", 5, false},
		{"generic failure", "", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &wslDistroListError{cause: fakeProcessExit{code: tc.code}, output: []byte(tc.output)}
			if got := knownEmptyWSLListFailure(err); got != tc.want {
				t.Fatalf("knownEmptyWSLListFailure=%v, want %v", got, tc.want)
			}
		})
	}
	if !knownEmptyWSLListFailure(&wslDistroListError{cause: os.ErrNotExist}) {
		t.Fatal("missing wsl.exe should be a known-empty failure")
	}
	if knownEmptyWSLListFailure(&wslDistroListError{cause: context.Canceled}) {
		t.Fatal("cancellation must not be treated as a clean host")
	}
}

func TestExplicitWSLDirAllowsSafePreflightFailedRetry(t *testing.T) {
	for _, tc := range []struct {
		name        string
		recordSID   string
		recordStage string
		guardSID    string
		guardStage  string
		wantErr     bool
	}{
		{"record only", testTargetSID, "preflight-failed", "", "", false},
		{"guard only", "", "", testTargetSID, "preflight-failed", false},
		{"record and guard", testTargetSID, "preflight-failed", testTargetSID, "preflight-failed", false},
		{"other user record", "S-1-5-21-200", "preflight-failed", "", "", true},
		{"other user guard", "", "", "S-1-5-21-200", "preflight-failed", true},
		{"unresolved record", testTargetSID, "winget-running", testTargetSID, "preflight-failed", true},
		{"unresolved guard", testTargetSID, "preflight-failed", testTargetSID, "winget-running", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --list --quiet": {{output: "The WSL optional component is not enabled. Please enable it and try again. Error: 0x8007007e", err: fakeProcessExit{code: 1}}},
				"features":           {{output: "[]"}},
			}}
			i := newFakeInstaller(t, runner)
			if tc.recordStage != "" {
				record, err := newWSLInstallRecord(tc.recordSID, tc.recordStage)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeWSLInstallRecord(record); err != nil {
					t.Fatal(err)
				}
			}
			if tc.guardStage != "" {
				guard := wslInstallGuard{
					Version: wslInstallGuardVersion, RunID: "prior", TargetSID: tc.guardSID,
					Stage: tc.guardStage, UpdatedAt: time.Now().UTC(),
				}
				if err := i.writeMachineGuard(guard); err != nil {
					t.Fatal(err)
				}
			}
			err := preflightWSLLocation(context.Background(), Options{
				Distro: "flashserver_ubuntu",
				WSLDir: filepath.Join(t.TempDir(), "other-drive"),
			}, i)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v; calls=%v", err, tc.wantErr, runner.calls)
			}
			if containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "--import") {
				t.Fatalf("preflight started provisioning: %v", runner.calls)
			}
		})
	}
}

func TestExplicitWSLDirExistingUnownedDistroStillStops(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet": {{output: "OtherUbuntu"}},
		"features":           {registrationReplyFor("OtherUbuntu", filepath.Join(t.TempDir(), "existing"))},
	}}
	i := newFakeInstaller(t, runner)
	err := preflightWSLLocation(context.Background(), Options{Distro: "OtherUbuntu", WSLDir: filepath.Join(t.TempDir(), "requested")}, i)
	if !errors.Is(err, ErrWSLUnknown) || containsWSLCall(runner.calls, "--install") {
		t.Fatalf("unowned distro was not protected: err=%v calls=%v", err, runner.calls)
	}
}

func TestCleanExplicitWSLDirReachesTargetImport(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	target := filepath.Join(t.TempDir(), "other-drive")
	rootfs := filepath.Join(t.TempDir(), "ubuntu.tar.xz")
	if err := os.WriteFile(rootfs, []byte("fake rootfs"), 0600); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet": {
			{output: "Windows Subsystem for Linux has no installed distributions.", err: fakeProcessExit{code: 1}},
			{output: ""}, {output: ""}, {output: ""}, {output: "flashserver_ubuntu"},
		},
		"wsl --status":                              {{output: "Default Version: 2"}, {output: "Default Version: 2"}},
		"wsl --list --verbose":                      {{output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}},
		"wsl -d flashserver_ubuntu -u root -- true": {{}, {}},
		"wsl --import flashserver_ubuntu " + target + " " + rootfs + " --version 2": {{}},
		"features": {{output: "[]"}, featureReply("Enabled", "Enabled"), registrationReply(target), registrationReply(target)},
	}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "wsl --import flashserver_ubuntu") {
			_ = os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("disposable"), 0600)
		}
	}
	i := newFakeInstaller(t, runner)
	var out bytes.Buffer
	i.out = &out
	opts := Options{Distro: "flashserver_ubuntu", WSLDir: target, DistroRootfs: rootfs}
	if err := prepareWSLGuestForInstall(context.Background(), opts, i, &out, 8); err != nil {
		t.Fatalf("first-install chain: %v; calls=%v", err, runner.calls)
	}
	if !containsWSLCall(runner.calls, "--import flashserver_ubuntu "+target) || !distroMarkerOwns(opts.Distro) {
		t.Fatalf("target import/ownership missing: calls=%v", runner.calls)
	}
}

func TestOwnedGuestFailureRestoresVMPRecoveryAtBothEntrypoints(t *testing.T) {
	for _, entry := range []string{"install step 1", "ensureWSL shortcut"} {
		for _, tc := range []struct {
			name       string
			vmState    string
			guestAgain fakeWSLReply
			wantReboot bool
			wantGuest  bool
		}{
			{"VMP disabled", "Disabled", fakeWSLReply{}, true, false},
			{"VMP enabled Guest still fails", "Enabled", fakeWSLReply{err: fakeProcessExit{code: 1}}, false, true},
			{"VMP checked Guest recovers", "Enabled", fakeWSLReply{}, false, false},
		} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				t.Setenv("LOCALAPPDATA", t.TempDir())
				if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
					t.Fatal(err)
				}
				runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
					"wsl --status":                              {{output: "Default Version: 2"}, {output: "Default Version: 2"}},
					"wsl --list --quiet":                        {{output: "flashserver_ubuntu"}, {output: "flashserver_ubuntu"}, {output: "flashserver_ubuntu"}},
					"wsl --list --verbose":                      {{output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}, {output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped 2"}},
					"wsl -d flashserver_ubuntu -u root -- true": {{err: fakeProcessExit{code: 1}}, tc.guestAgain, {}, {}},
					"features":                                  {featureReply("Enabled", tc.vmState)},
					"dism /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart": {{}},
				}}
				i := newFakeInstaller(t, runner)
				opts := Options{Distro: "flashserver_ubuntu"}
				var err error
				if entry == "install step 1" {
					var out bytes.Buffer
					i.out = &out
					err = prepareWSLGuestForInstall(context.Background(), opts, i, &out, 8)
				} else {
					err = ensureWSLWithPolicy(context.Background(), opts, i, testWSLPolicy())
				}
				if tc.wantReboot && !errors.Is(err, ErrRebootRequired) {
					t.Fatalf("err=%v, want reboot; calls=%v", err, runner.calls)
				}
				if tc.wantGuest && (!errors.Is(err, errWSLGuestProbe) || !strings.Contains(err.Error(), "initial probe")) {
					t.Fatalf("err=%v, want combined Guest diagnostic; calls=%v", err, runner.calls)
				}
				if !tc.wantReboot && !tc.wantGuest && err != nil {
					t.Fatalf("recovered Guest: %v; calls=%v", err, runner.calls)
				}
				if tc.wantReboot != (countWSLCall(runner.calls, "/enable-feature /featurename:VirtualMachinePlatform") == 1) {
					t.Fatalf("unexpected DISM recovery: %v", runner.calls)
				}
				if containsWSLCall(runner.calls, "--install") || containsWSLCall(runner.calls, "winget") {
					t.Fatalf("started a second WSL package installer: %v", runner.calls)
				}
			})
		}
	}
}

func TestGuestRecoveryRejectsUnknownOwnershipVersionAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		owned   bool
		version string
		guest   fakeWSLReply
		cancel  bool
	}{
		{"unowned distro", false, "2", fakeWSLReply{}, false},
		{"WSL1 distro", true, "1", fakeWSLReply{}, false},
		{"user cancellation", true, "2", fakeWSLReply{block: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			if tc.owned {
				if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
					t.Fatal(err)
				}
			}
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --status":                              {{output: "Default Version: 2"}},
				"wsl --list --quiet":                        {{output: "flashserver_ubuntu"}},
				"wsl --list --verbose":                      {{output: "NAME STATE VERSION\n* flashserver_ubuntu Stopped " + tc.version}},
				"wsl -d flashserver_ubuntu -u root -- true": {tc.guest},
			}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				runner.onCall = func(key string, _ []string) {
					if strings.Contains(key, "-u root -- true") {
						cancel()
					}
				}
			}
			i := newFakeInstaller(t, runner)
			var out bytes.Buffer
			i.out = &out
			err := prepareWSLGuestForInstall(ctx, Options{Distro: "flashserver_ubuntu"}, i, &out, 8)
			if err == nil || containsWSLCall(runner.calls, "dism ") || containsWSLCall(runner.calls, "--install") {
				t.Fatalf("unsafe recovery after %s: err=%v calls=%v", tc.name, err, runner.calls)
			}
			if tc.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel error=%v", err)
			}
		})
	}
}

func TestExplicitLegacyAndCustomMoveRejectedBeforeInstall(t *testing.T) {
	for _, name := range []string{"Ubuntu", "CustomUbuntu"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			source := filepath.Join(base, "existing")
			target := filepath.Join(base, "requested")
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				"wsl --list --quiet": {{output: name}},
				"features":           {registrationReplyFor(name, source)},
			}}
			i := newFakeInstaller(t, runner)
			if err := writeDistroMarker(name); err != nil {
				t.Fatal(err)
			}
			err := preflightWSLLocation(context.Background(), Options{Distro: name, WSLDir: target}, i)
			if err == nil || !strings.Contains(err.Error(), "unsupported") || containsWSLCall(runner.calls, "--install") {
				t.Fatalf("err=%v calls=%v", err, runner.calls)
			}
		})
	}
}

func TestNewCustomDistroMayUseExplicitWSLDir(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "store")
	target := filepath.Join(base, "requested")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet":           {{output: ""}},
		"features":                     {registrationReplyFor("CustomUbuntu", source), registrationReplyFor("CustomUbuntu", target)},
		"wsl --help":                   {{output: "--manage --move"}},
		"wsl --terminate CustomUbuntu": {{}},
		"wsl --manage CustomUbuntu --move " + target: {{}},
	}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--manage CustomUbuntu --move") {
			_ = os.MkdirAll(target, 0700)
			_ = os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("moved"), 0600)
		}
	}
	i := newFakeInstaller(t, runner)
	opts := Options{Distro: "CustomUbuntu", WSLDir: target}
	if err := preflightWSLLocation(context.Background(), opts, i); err != nil {
		t.Fatal(err)
	}
	i.newDistro = true
	if err := moveDistro(context.Background(), opts, i); err != nil {
		t.Fatal(err)
	}
}

// WSL 3.x exits non-zero from `wsl --help` while still printing the full
// command list; the move must use the parsed list instead of the exit code.
func TestMoveAcceptsHelpWhenWSLExitsNonZero(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "store")
	target := filepath.Join(base, "requested")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet":           {{output: ""}},
		"features":                     {registrationReplyFor("CustomUbuntu", source), registrationReplyFor("CustomUbuntu", target)},
		"wsl --help":                   {{output: "--manage --move", err: fakeProcessExit{code: 1}}},
		"wsl --terminate CustomUbuntu": {{}},
		"wsl --manage CustomUbuntu --move " + target: {{}},
	}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--manage CustomUbuntu --move") {
			_ = os.MkdirAll(target, 0700)
			_ = os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("moved"), 0600)
		}
	}
	i := newFakeInstaller(t, runner)
	opts := Options{Distro: "CustomUbuntu", WSLDir: target}
	if err := preflightWSLLocation(context.Background(), opts, i); err != nil {
		t.Fatal(err)
	}
	i.newDistro = true
	if err := moveDistro(context.Background(), opts, i); err != nil {
		t.Fatal(err)
	}
}

func TestUnownedNamedDistroCannotMove(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	base := t.TempDir()
	source := filepath.Join(base, "source")
	target := filepath.Join(base, "target")
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet": {{output: "flashserver_ubuntu"}},
		"features":           {registrationReply(source), registrationReply(source)},
	}}
	i := newFakeInstaller(t, runner)
	opts := Options{Distro: "flashserver_ubuntu", WSLDir: target}
	if err := preflightWSLLocation(context.Background(), opts, i); err == nil || containsWSLCall(runner.calls, "--install") {
		t.Fatalf("unowned relocation must stop before provisioning: err=%v calls=%v", err, runner.calls)
	}
	err := moveDistro(context.Background(), opts, i)
	if err == nil || containsWSLCall(runner.calls, "--move") || containsWSLCall(runner.calls, "--terminate") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
}

func TestUnknownBasePathStopsSuggestedReuse(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := writeDistroMarker("Ubuntu"); err != nil {
		t.Fatal(err)
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"features": {{err: errors.New("registry access denied")}},
	}}
	i := newFakeInstaller(t, runner)
	err := moveDistro(context.Background(), Options{Distro: "Ubuntu", WSLDir: filepath.Join(t.TempDir(), "target"), WSLDirDefault: true}, i)
	if err == nil || containsWSLCall(runner.calls, "--move") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
}

func TestManualWSLRecoverySafety(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		pid         int
		activity    processActivityState
		confirm     bool
		wantReset   bool
	}{
		{name: "proven not started", stage: "preflight-failed", confirm: true, wantReset: true},
		{name: "normal package completion", stage: "package-installed", confirm: true},
		{name: "still installing", stage: "unknown", pid: 10, activity: processActivityActive, confirm: true},
		{name: "process cannot be verified", stage: "unknown", pid: 10, activity: processActivityUnknown, confirm: true},
		{name: "abnormal exit after manual Store check", stage: "unknown", pid: 10, activity: processActivityInactive, confirm: true, wantReset: true},
		{name: "manual confirmation required", stage: "unknown", pid: 10, activity: processActivityInactive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			processKey := fakeWSLCommandKey("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", resetWSLProcessQueryScript})
			distroKey := fakeWSLCommandKey("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", resetWSLDistroQueryScript})
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
				processKey:           {{output: "[]"}},
				distroKey:            {{output: "[]"}},
				"wsl --status":       {{err: fakeProcessExit{code: 1}}},
				"wsl --list --quiet": {{err: fakeProcessExit{code: 1}}},
			}}
			i := newFakeInstaller(t, runner)
			i.processActivity = func(int, int64) (processActivityState, error) { return tc.activity, nil }
			record, err := newWSLInstallRecord("S-1-5-21-100", tc.stage)
			if err != nil {
				t.Fatal(err)
			}
			record.PID = tc.pid
			if err := writeWSLInstallRecord(record); err != nil {
				t.Fatal(err)
			}
			if err := writeMachineWSLGuard(i, machineGuardForRecord(record, tc.stage)); err != nil {
				t.Fatal(err)
			}
			err = resetWSLRecoveryWithInstaller(context.Background(), Options{Distro: "flashserver_ubuntu", ConfirmStoreIdle: tc.confirm}, i)
			if (err == nil) != tc.wantReset {
				t.Fatalf("reset err=%v calls=%v", err, runner.calls)
			}
			guard, _, err := readMachineWSLGuard(i)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantReset {
				if guard.Stage != "preflight-failed" {
					t.Fatalf("guard=%+v", guard)
				}
				if err := checkMachineWSLHistory(context.Background(), Options{Distro: "flashserver_ubuntu"}, i, testWSLPolicy(), record.TargetSID, wslProbeResult{}); err != nil {
					t.Fatalf("safe retry blocked: %v", err)
				}
			} else if guard.Stage != tc.stage {
				t.Fatalf("unsafe reset: %+v", guard)
			}
		})
	}
}
func TestOfficialGuardKeepsPerUserRecordRunID(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	runner := &fakeWSLRunner{t: t}
	i := newFakeInstaller(t, runner)
	i.targetSID = testTargetSID
	record, err := newWSLInstallRecord(testTargetSID, "preflight-failed")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLInstallRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := i.writeMachineGuard(machineGuardForRecord(record, "preflight-failed")); err != nil {
		t.Fatal(err)
	}

	guard, err := beginOfficialWSLGuard(i)
	if err != nil {
		t.Fatal(err)
	}
	if guard == nil || guard.RunID == "" {
		t.Fatal("official guard was not created")
	}
	got, ok, err := readWSLInstallRecord()
	if err != nil || !ok {
		t.Fatalf("read record: ok=%v err=%v", ok, err)
	}
	if !strings.EqualFold(got.RunID, guard.RunID) || got.Stage != "official-running" {
		t.Fatalf("per-user record = %+v; machine run = %s", got, guard.RunID)
	}

	if err := finishOfficialWSLGuard(i, guard, "unknown"); err != nil {
		t.Fatal(err)
	}
	got, _, err = readWSLInstallRecord()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(got.RunID, guard.RunID) || got.Stage != "unknown" {
		t.Fatalf("per-user record after failure = %+v; machine run = %s", got, guard.RunID)
	}
}

func TestResetWSLRecoveryReconcilesSameUserRunIDMismatch(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	processKey := fakeWSLCommandKey("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", resetWSLProcessQueryScript})
	distroKey := fakeWSLCommandKey("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", resetWSLDistroQueryScript})
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		processKey:           {{output: "[]"}},
		distroKey:            {{output: "[]"}},
		"wsl --status":       {{err: fakeProcessExit{code: 1}}},
		"wsl --list --quiet": {{err: fakeProcessExit{code: 1}}},
	}}
	i := newFakeInstaller(t, runner)
	record, err := newWSLInstallRecord("S-1-5-21-100", "preflight-failed")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWSLInstallRecord(record); err != nil {
		t.Fatal(err)
	}
	guard := machineGuardForRecord(record, "preflight-failed")
	guard.RunID = "official-run-without-a-user-record"
	if err := i.writeMachineGuard(guard); err != nil {
		t.Fatal(err)
	}

	err = resetWSLRecoveryWithInstaller(context.Background(), Options{
		Distro: "flashserver_ubuntu", ConfirmStoreIdle: true,
	}, i)
	if err != nil {
		t.Fatalf("reset with same-user run ID mismatch: %v", err)
	}
	got, ok, err := readWSLInstallRecord()
	if err != nil || !ok {
		t.Fatalf("read reconciled record: ok=%v err=%v", ok, err)
	}
	if !strings.EqualFold(got.RunID, guard.RunID) || got.Stage != "preflight-failed" {
		t.Fatalf("reconciled record = %+v; want run %s", got, guard.RunID)
	}
}

func newOwnedMoveInstaller(t *testing.T, runner *fakeWSLRunner) *installer {
	t.Helper()
	i := newFakeInstaller(t, runner)
	if err := writeDistroMarker("flashserver_ubuntu"); err != nil {
		t.Fatal(err)
	}
	return i
}
func TestMoveDistroStateTable(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		consent               bool
		firstErr, shutdownErr error
		same, mismatch        bool
		otherRunning          bool
	}{
		{name: "same path", same: true},
		{name: "target only move succeeds"},
		{name: "other distro stays running", otherRunning: true},
		{name: "target only move fails without consent", firstErr: fakeProcessExit{code: 1}},
		{name: "authorized global retry", firstErr: fakeProcessExit{code: 1}, consent: true},
		{name: "authorized shutdown fails", firstErr: fakeProcessExit{code: 1}, consent: true, shutdownErr: fakeProcessExit{code: 2}},
		{name: "post move path mismatch", mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "source")
			target := filepath.Join(t.TempDir(), "target")
			os.MkdirAll(source, 0700)
			os.WriteFile(filepath.Join(source, "ext4.vhdx"), []byte("existing"), 0600)
			if tc.same {
				target = source
			}
			final := target
			if tc.mismatch {
				final = source
			}
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"features": {registrationReply(source)}, "wsl --help": {{output: "--manage --move"}}, "wsl --terminate flashserver_ubuntu": {{}}, "wsl --manage flashserver_ubuntu --move " + target: {{err: tc.firstErr}}, "wsl --shutdown": {{err: tc.shutdownErr}}}}
			if tc.otherRunning {
				runner.add("wsl --list --running --quiet", fakeWSLReply{output: "Ubuntu\nflashserver_ubuntu"})
			}
			if !tc.same {
				if tc.firstErr != nil {
					runner.add("features", registrationReply(source))
				}
				if tc.consent && tc.firstErr != nil && tc.shutdownErr == nil {
					runner.add("features", registrationReply(source))
				}
				if tc.firstErr == nil || (tc.consent && tc.shutdownErr == nil) {
					runner.add("features", registrationReply(final))
				}
				if tc.consent && tc.firstErr != nil && tc.shutdownErr == nil {
					runner.add("wsl --manage flashserver_ubuntu --move "+target, fakeWSLReply{})
				}
			}
			runner.onCall = func(key string, _ []string) {
				if strings.Contains(key, "--manage flashserver_ubuntu --move") && (tc.firstErr == nil || len(runner.calls) > 4) && !tc.mismatch {
					os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("moved"), 0600)
				}
			}
			i := newOwnedMoveInstaller(t, runner)
			var output bytes.Buffer
			i.out = &output
			err := moveDistro(context.Background(), Options{Distro: "flashserver_ubuntu", WSLDir: target, AllowGlobalWSLShutdown: tc.consent}, i)
			wantErr := (tc.firstErr != nil && (!tc.consent || tc.shutdownErr != nil)) || tc.mismatch
			if (err != nil) != wantErr {
				t.Fatalf("err=%v calls=%v", err, runner.calls)
			}
			if !tc.consent && containsWSLCall(runner.calls, "--shutdown") {
				t.Fatal("unauthorized shutdown")
			}
			if tc.otherRunning && containsWSLCall(runner.calls, "--terminate Ubuntu") {
				t.Fatal("unrelated distribution was stopped")
			}
			if tc.same && len(runner.calls) != 1 {
				t.Fatal(runner.calls)
			}
			if tc.firstErr != nil && !tc.consent && !strings.Contains(err.Error(), "not authorized") {
				t.Fatal(err)
			}
			if tc.consent && tc.firstErr != nil && countWSLCall(runner.calls, "--shutdown") != 1 {
				t.Fatal(runner.calls)
			}
			if _, e := os.Stat(filepath.Join(source, "ext4.vhdx")); e != nil {
				t.Fatal("source was deleted")
			}
		})
	}
}

func TestImportLocationAndFailureSafety(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		prepareErr   error
		importErr    error
		expectedErr  bool
	}{
		{name: "default"}, {name: "custom D drive", target: `D:\FlashServer Data`},
		{name: "spaces and Chinese", target: "中文 with space"},
		{name: "target has files", target: "occupied", expectedErr: true},
		{name: "target not writable", target: "unwritable", prepareErr: errors.New("access denied"), expectedErr: true},
		{name: "import failure preserves target", target: "failed", importErr: fakeProcessExit{code: 1}, expectedErr: true},
		{name: "disk full import preserves target", target: "diskfull", importErr: fakeProcessExit{code: 112}, expectedErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("LOCALAPPDATA", base)
			target := tc.target
			if target == "" {
				target = filepath.Join(base, "wsl", "flashserver_ubuntu")
			}
			if target == "occupied" || target == "unwritable" || target == "failed" || target == "diskfull" || strings.Contains(target, "中文") {
				target = filepath.Join(base, target)
			}
			if tc.name == "target has files" {
				os.MkdirAll(target, 0700)
				os.WriteFile(filepath.Join(target, "keep.txt"), []byte("keep"), 0600)
			}
			rootfs := filepath.Join(base, "rootfs.tar.xz")
			os.WriteFile(rootfs, []byte("fake"), 0600)
			absTarget, err := filepath.Abs(target)
			if err != nil {
				t.Fatal(err)
			}
			runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"wsl --list --quiet": {{}}, "wsl --import flashserver_ubuntu " + absTarget + " " + rootfs + " --version 2": {{err: tc.importErr}}}}
			i := newFakeInstaller(t, runner)
			if tc.name == "custom D drive" || tc.prepareErr != nil {
				i.prepareLocation = func(string) error { return tc.prepareErr }
			}
			err = importDistroRootfs(context.Background(), Options{Distro: "flashserver_ubuntu", WSLDir: func() string {
				if tc.name == "default" {
					return ""
				}
				return target
			}(), DistroRootfs: rootfs}, i)
			if (err != nil) != tc.expectedErr {
				t.Fatalf("err=%v calls=%v", err, runner.calls)
			}
			if tc.name == "custom D drive" && !containsWSLCall(runner.calls, `D:\FlashServer Data`) {
				t.Fatal(runner.calls)
			}
			if tc.name == "target has files" {
				data, _ := os.ReadFile(filepath.Join(target, "keep.txt"))
				if string(data) != "keep" {
					t.Fatal("existing file changed")
				}
			}
			if tc.name == "import failure preserves target" || tc.name == "disk full import preserves target" {
				if _, e := os.Stat(target); e != nil {
					t.Fatal("target deleted")
				}
			}
		})
	}
}

func TestCancellationDuringImportWaitsForCommandAndChecksLocation(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "distro")
	rootfs := filepath.Join(base, "rootfs.tar.xz")
	if err := os.WriteFile(rootfs, []byte("fake"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --list --quiet": {{}, {output: "flashserver_ubuntu"}},
		"features":           {registrationReply(target)},
		"wsl --import flashserver_ubuntu " + target + " " + rootfs + " --version 2": {{}},
	}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--import flashserver_ubuntu") {
			cancel()
			if err := os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("imported"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	i := newFakeInstaller(t, runner)
	err := importDistroRootfs(ctx, Options{Distro: "flashserver_ubuntu", WSLDir: target, DistroRootfs: rootfs}, i)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "setup stopped before later steps") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
	if _, err := os.Stat(filepath.Join(target, "ext4.vhdx")); err != nil {
		t.Fatal("import result was not preserved")
	}
}

func TestCancelledInstallDoesNotProbeOrFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	i := &installer{out: io.Discard, runner: func(context.Context, string, ...string) ([]byte, error) { cancel(); return nil, context.Canceled }}
	attempt := runWSLInstallAttempt(ctx, i, testWSLPolicy(), "--install", "--no-distribution")
	err := stopWSLAfterBlock(attempt.blockingError(ctx), attempt.name, attempt.summary(), "not attempted")
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrWSLTimeout) || !strings.Contains(err.Error(), "user cancelled") {
		t.Fatal(err)
	}
}

func TestWaitForWSLRuntimeWritesRepeatedProbeOutputOnce(t *testing.T) {
	repeated := make([]fakeWSLReply, 64)
	for n := range repeated {
		repeated[n] = fakeWSLReply{output: "WSL runtime is not installed\r\n", err: fakeProcessExit{code: 1}}
	}
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"wsl --status":       append([]fakeWSLReply(nil), repeated...),
		"wsl --list --quiet": append([]fakeWSLReply(nil), repeated...),
	}}
	i := newFakeInstaller(t, runner)
	var output bytes.Buffer
	diag = &output
	policy := testWSLPolicy()
	policy.verifyTimeout = 20 * time.Millisecond
	policy.pollInterval = time.Millisecond

	ready, err := waitForWSLRuntime(context.Background(), i, policy)
	if ready || err == nil {
		t.Fatalf("ready=%v err=%v, want a failed probe result", ready, err)
	}
	if len(runner.calls) < 4 {
		t.Fatalf("probe did not retry during the configured verification window: %v", runner.calls)
	}
	if got := strings.Count(output.String(), "WSL runtime is not installed"); got != 1 {
		t.Fatalf("identical probe diagnostics repeated %d times in the log: %q", got, output.String())
	}
	if !strings.Contains(output.String(), "WSL runtime is not installed") {
		t.Fatalf("the underlying WSL failure evidence was lost: %q", output.String())
	}
}

func containsWSLCall(calls [][]string, fragment string) bool {
	for _, call := range calls {
		if strings.Contains(strings.Join(call, " "), fragment) {
			return true
		}
	}
	return false
}

func countWSLCall(calls [][]string, fragment string) int {
	count := 0
	for _, call := range calls {
		if strings.Contains(strings.Join(call, " "), fragment) {
			count++
		}
	}
	return count
}

func assertNoBareWSLInstall(t *testing.T, calls [][]string) {
	t.Helper()
	for _, call := range calls {
		if len(call) == 2 && strings.EqualFold(filepath.Base(call[0]), "wsl.exe") && call[1] == "--install" {
			t.Fatalf("bare wsl --install may add a default distribution: %v", calls)
		}
	}
}

func TestMoveCancelledNeverShutsDown(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	target := filepath.Join(base, "target")
	os.MkdirAll(source, 0700)
	os.WriteFile(filepath.Join(source, "ext4.vhdx"), []byte("keep"), 0600)
	ctx, cancel := context.WithCancel(context.Background())
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"features": {registrationReply(source)}, "wsl --help": {{output: "--manage --move"}}, "wsl --terminate flashserver_ubuntu": {{}}, "wsl --manage flashserver_ubuntu --move " + target: {{err: context.Canceled}}}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--manage flashserver_ubuntu --move") {
			cancel()
		}
	}
	i := newOwnedMoveInstaller(t, runner)
	err := moveDistro(ctx, Options{Distro: "flashserver_ubuntu", WSLDir: target, AllowGlobalWSLShutdown: true}, i)
	if !errors.Is(err, context.Canceled) || containsWSLCall(runner.calls, "--shutdown") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
}

func TestCancellationDuringMoveWaitsForCommandAndChecksLocation(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	target := filepath.Join(base, "target")
	cancelFile := filepath.Join(base, "cancel.txt")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "ext4.vhdx"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{
		"features":                           {registrationReply(source), registrationReply(target)},
		"wsl --help":                         {{output: "--manage --move"}},
		"wsl --terminate flashserver_ubuntu": {{}},
		"wsl --manage flashserver_ubuntu --move " + target: {{}},
	}}
	runner.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--manage flashserver_ubuntu --move") {
			if err := os.WriteFile(cancelFile, []byte("cancel"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("moved"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	i := newOwnedMoveInstaller(t, runner)
	err := moveDistro(ctx, Options{Distro: "flashserver_ubuntu", WSLDir: target, CancelFile: cancelFile, AllowGlobalWSLShutdown: true}, i)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "setup stopped before later steps") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
	if countWSLCall(runner.calls, "--manage flashserver_ubuntu --move") != 1 || containsWSLCall(runner.calls, "--shutdown") {
		t.Fatal(runner.calls)
	}
}
func TestFailedMoveCanRetryWithoutLosingSource(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	target := filepath.Join(base, "target")
	os.MkdirAll(source, 0700)
	os.WriteFile(filepath.Join(source, "ext4.vhdx"), []byte("keep"), 0600)
	opts := Options{Distro: "flashserver_ubuntu", WSLDir: target}
	first := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"features": {registrationReply(source), registrationReply(source)}, "wsl --help": {{output: "--manage --move"}}, "wsl --terminate flashserver_ubuntu": {{}}, "wsl --manage flashserver_ubuntu --move " + target: {{err: fakeProcessExit{code: 1}}}}}
	i := newOwnedMoveInstaller(t, first)
	if err := moveDistro(context.Background(), opts, i); err == nil {
		t.Fatal("first move should fail")
	}
	if _, err := os.Stat(filepath.Join(source, "ext4.vhdx")); err != nil {
		t.Fatal("source lost")
	}
	second := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"features": {registrationReply(source), registrationReply(target)}, "wsl --help": {{output: "--manage --move"}}, "wsl --terminate flashserver_ubuntu": {{}}, "wsl --manage flashserver_ubuntu --move " + target: {{}}}}
	second.onCall = func(key string, _ []string) {
		if strings.Contains(key, "--manage flashserver_ubuntu --move") {
			os.WriteFile(filepath.Join(target, "ext4.vhdx"), []byte("moved"), 0600)
		}
	}
	i = newOwnedMoveInstaller(t, second)
	if err := moveDistro(context.Background(), opts, i); err != nil {
		t.Fatal(err)
	}
	if containsWSLCall(second.calls, "--shutdown") {
		t.Fatal("unapproved shutdown")
	}
}

func TestExistingDistroRejectsOccupiedTarget(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	target := filepath.Join(base, "occupied")
	os.MkdirAll(source, 0700)
	os.MkdirAll(target, 0700)
	os.WriteFile(filepath.Join(source, "ext4.vhdx"), []byte("source"), 0600)
	os.WriteFile(filepath.Join(target, "user.txt"), []byte("user"), 0600)
	runner := &fakeWSLRunner{replies: map[string][]fakeWSLReply{"features": {registrationReply(source)}}}
	i := newFakeInstaller(t, runner)
	err := moveDistro(context.Background(), Options{Distro: "flashserver_ubuntu", WSLDir: target}, i)
	if err == nil || containsWSLCall(runner.calls, "--terminate") || containsWSLCall(runner.calls, "--shutdown") || containsWSLCall(runner.calls, "--move") {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
	data, _ := os.ReadFile(filepath.Join(target, "user.txt"))
	if string(data) != "user" {
		t.Fatal("user file changed")
	}
}
