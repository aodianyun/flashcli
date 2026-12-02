//go:build windows

package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func powershellFeatureReply(feature, state string) fakeWSLReply {
	return fakeWSLReply{output: feature + "=" + state + "\n"}
}

func dismFeatureReply(feature, state string) fakeWSLReply {
	return fakeWSLReply{output: fmt.Sprintf("Feature Name : %s\r\nState : %s\r\nThe operation completed successfully.\r\n", feature, state)}
}

func queuePowerShellFeature(runner *fakeWSLRunner, feature string, replies ...fakeWSLReply) {
	runner.replies["feature-query:"+feature] = append(runner.replies["feature-query:"+feature], replies...)
}

func startSingleWinGetAndStop(i *installer, events *[]string) *int {
	starts := 0
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		if events != nil {
			*events = append(*events, "winget-store-install")
		}
		return childProcessResult{started: true, pid: 991, processCreated: 992, startedAt: time.Now()}
	}
	return &starts
}

func featureCallPositions(runner *fakeWSLRunner, feature string) []int {
	positions := make([]int, 0, 2)
	for index, call := range runner.calls {
		if fakeWSLFeatureName(call[0], call[1:]) == feature {
			positions = append(positions, index)
		}
	}
	return positions
}

func requireNoOnlineOrEnableCommands(t *testing.T, runner *fakeWSLRunner) {
	t.Helper()
	for _, forbidden := range []string{"wsl --install", "--update", "/enable-feature"} {
		if containsWSLCall(runner.calls, forbidden) {
			t.Fatalf("unexpected command %q in preflight: %v", forbidden, runner.calls)
		}
	}
}

func captureFeatureDiagnostics(t *testing.T) *bytes.Buffer {
	t.Helper()
	previous := diag
	buffer := &bytes.Buffer{}
	diag = buffer
	t.Cleanup(func() { diag = previous })
	return buffer
}

func TestEnsureWSLWithPolicyTwoDisabledComponentsEnterWinGet(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], powershellFeatureReply(wslFeatures[0], "Disabled"))
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Disabled"))
	events := recordRouteEvents(runner)
	starts := startSingleWinGetAndStop(i, events)

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLTimeout) || *starts != 1 {
		t.Fatalf("error=%v WinGet starts=%d; want one WinGet start after both disabled states were confirmed", err, *starts)
	}
	first := featureCallPositions(runner, wslFeatures[0])
	second := featureCallPositions(runner, wslFeatures[1])
	wingetPosition := eventPosition(*events, "winget-store-install")
	featuresBeforeWinGet := 0
	if wingetPosition >= 0 {
		for _, event := range (*events)[:wingetPosition] {
			if event == "features" {
				featuresBeforeWinGet++
			}
		}
	}
	if len(first) != 1 || len(second) != 1 || wingetPosition < 0 || featuresBeforeWinGet != 2 {
		t.Fatalf("unexpected query/install order: calls=%v events=%v", runner.calls, *events)
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyRetriesSecondComponentBeforeWinGet(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], powershellFeatureReply(wslFeatures[0], "Disabled"))
	queuePowerShellFeature(runner, wslFeatures[1],
		fakeWSLReply{output: "transient component query failure\n", err: fakeProcessExit{code: 1}},
		powershellFeatureReply(wslFeatures[1], "Disabled"),
	)
	log := captureFeatureDiagnostics(t)
	events := recordRouteEvents(runner)
	starts := startSingleWinGetAndStop(i, events)

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLTimeout) || *starts != 1 {
		t.Fatalf("error=%v WinGet starts=%d; want one WinGet start after the retry succeeds", err, *starts)
	}
	if got := len(featureCallPositions(runner, wslFeatures[0])); got != 1 {
		t.Fatalf("first component calls=%d, want 1: %v", got, runner.calls)
	}
	if got := len(featureCallPositions(runner, wslFeatures[1])); got != 2 {
		t.Fatalf("second component calls=%d, want initial failure plus one retry: %v", got, runner.calls)
	}
	if strings.Index(log.String(), `component="VirtualMachinePlatform" method=PowerShell`) < 0 || !strings.Contains(log.String(), "exit_code=1") || !strings.Contains(log.String(), "retried=true") || !strings.Contains(log.String(), `source="PowerShell"`) || !strings.Contains(log.String(), `stdout="transient component query failure\n"`) || !strings.Contains(log.String(), `stderr=""`) {
		t.Fatalf("retry/final-source diagnostics are incomplete: %s", log.String())
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyAllowsSlowComponentWithinDedicatedBudget(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], fakeWSLReply{output: wslFeatures[0] + "=Disabled\n", delay: 25 * time.Millisecond})
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Disabled"))
	starts := startSingleWinGetAndStop(i, nil)
	policy := testWSLPolicy()
	policy.commandTimeout = time.Millisecond
	policy.componentQueryTimeout = 250 * time.Millisecond

	startedAt := time.Now()
	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	elapsed := time.Since(startedAt)
	if !errors.Is(err, ErrWSLTimeout) || *starts != 1 {
		t.Fatalf("error=%v WinGet starts=%d; want preflight to finish its slow component query", err, *starts)
	}
	if elapsed < 20*time.Millisecond || elapsed >= policy.componentQueryTimeout {
		t.Fatalf("preflight elapsed=%s; want a query longer than the old command budget but within its component budget", elapsed)
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyUsesDISMAfterPowerShellNonzeroExit(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0],
		fakeWSLReply{output: "CBS query failed\n", err: fakeProcessExit{code: 1}},
		fakeWSLReply{output: "CBS query failed again\n", err: fakeProcessExit{code: 1}},
	)
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Enabled"))
	runner.add("dism /English /Online /Get-FeatureInfo /FeatureName:"+wslFeatures[0], dismFeatureReply(wslFeatures[0], "Disabled"))
	log := captureFeatureDiagnostics(t)
	starts := startSingleWinGetAndStop(i, nil)

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLTimeout) || *starts != 1 {
		t.Fatalf("error=%v WinGet starts=%d; want DISM-confirmed feature state to reach channel selection", err, *starts)
	}
	if countWSLCall(runner.calls, "/Get-FeatureInfo /FeatureName:"+wslFeatures[0]) != 1 {
		t.Fatalf("DISM fallback count/arguments are wrong: %v", runner.calls)
	}
	if !strings.Contains(log.String(), `method=DISM`) || !strings.Contains(log.String(), `source="DISM"`) || !strings.Contains(log.String(), "dism_fallback=true") {
		t.Fatalf("DISM fallback diagnostics are incomplete: %s", log.String())
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyRejectsInvalidDISMFallback(t *testing.T) {
	for _, test := range []struct {
		name     string
		reply    fakeWSLReply
		wantCode bool
	}{
		{name: "nonzero exit", reply: fakeWSLReply{output: "DISM failed\n", err: fakeProcessExit{code: 740}}, wantCode: true},
		{name: "missing state field", reply: fakeWSLReply{output: "Feature Name : " + wslFeatures[0] + "\nThe operation completed successfully.\n"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			i, runner, _ := newWingetFixture(t)
			queuePowerShellFeature(runner, wslFeatures[0],
				fakeWSLReply{err: fakeProcessExit{code: 1}},
				fakeWSLReply{err: fakeProcessExit{code: 1}},
			)
			queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Enabled"))
			runner.add("dism /English /Online /Get-FeatureInfo /FeatureName:"+wslFeatures[0], test.reply, test.reply)
			starts := 0
			i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
				starts++
				return childProcessResult{started: true, finished: true, exitCode: 0}
			}

			err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
			if !errors.Is(err, ErrWSLUnknown) || starts != 0 {
				t.Fatalf("error=%v WinGet starts=%d; want unresolved component state to stop before installation", err, starts)
			}
			if len(err.Error()) > 700 || strings.Contains(err.Error(), "Get-WindowsOptionalFeature") {
				t.Fatalf("preflight error is not suitable for the concise installer dialog: %v", err)
			}
			if countWSLCall(runner.calls, "/Get-FeatureInfo /FeatureName:"+wslFeatures[0]) != 2 {
				t.Fatalf("DISM fallback was not bounded to two attempts: %v", runner.calls)
			}
			requireNoOnlineOrEnableCommands(t, runner)
		})
	}
}

func TestEnsureWSLWithPolicyRechecksContradictoryPowerShellAndDISMStates(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0],
		fakeWSLReply{output: wslFeatures[0] + "=Disabled\n", err: fakeProcessExit{code: 1}},
		fakeWSLReply{output: wslFeatures[0] + "=Disabled\n", err: fakeProcessExit{code: 1}},
		powershellFeatureReply(wslFeatures[0], "Disabled"),
	)
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Enabled"))
	runner.add("dism /English /Online /Get-FeatureInfo /FeatureName:"+wslFeatures[0],
		dismFeatureReply(wslFeatures[0], "Enabled"),
		dismFeatureReply(wslFeatures[0], "Enabled"),
	)
	log := captureFeatureDiagnostics(t)
	starts := 0
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		return childProcessResult{started: true, finished: true, exitCode: 0}
	}

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrWSLUnknown) || starts != 0 {
		t.Fatalf("error=%v WinGet starts=%d; persistent disagreement must stop", err, starts)
	}
	if !strings.Contains(log.String(), "action=safe-recheck") || !strings.Contains(log.String(), "remained contradictory") {
		t.Fatalf("contradiction recheck was not recorded: %s", log.String())
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyTreatsPendingStatesAsRestartRequired(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], powershellFeatureReply(wslFeatures[0], "Enabled"))
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "DisablePending"))
	starts := 0
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		return childProcessResult{started: true, finished: false}
	}

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, testWSLPolicy())
	if !errors.Is(err, ErrRebootRequired) || starts != 0 {
		t.Fatalf("error=%v WinGet starts=%d; want pending component to require restart before installation", err, starts)
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyUsesDISMAfterPowerShellQueryTimeout(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], fakeWSLReply{block: true})
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Enabled"))
	runner.add("dism /English /Online /Get-FeatureInfo /FeatureName:"+wslFeatures[0], dismFeatureReply(wslFeatures[0], "Disabled"))
	log := captureFeatureDiagnostics(t)
	starts := startSingleWinGetAndStop(i, nil)
	policy := testWSLPolicy()
	policy.componentQueryTimeout = 20 * time.Millisecond

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	if !errors.Is(err, ErrWSLTimeout) || *starts != 1 {
		t.Fatalf("error=%v WinGet starts=%d; want bounded timeout and successful read-only fallback", err, *starts)
	}
	if countWSLCall(runner.calls, "/Get-FeatureInfo /FeatureName:"+wslFeatures[0]) != 1 || !strings.Contains(log.String(), "timed_out=true") {
		t.Fatalf("timeout/fallback was not bounded and recorded: calls=%v log=%s", runner.calls, log.String())
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyStopsWhenPowerShellAndDISMQueriesTimeOut(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], fakeWSLReply{block: true})
	queuePowerShellFeature(runner, wslFeatures[1], powershellFeatureReply(wslFeatures[1], "Enabled"))
	runner.add("dism /English /Online /Get-FeatureInfo /FeatureName:"+wslFeatures[0], fakeWSLReply{block: true})
	log := captureFeatureDiagnostics(t)
	starts := 0
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		return childProcessResult{started: true, finished: true, exitCode: 0}
	}
	policy := testWSLPolicy()
	policy.componentQueryTimeout = 20 * time.Millisecond

	err := ensureWSLWithPolicy(context.Background(), Options{}, i, policy)
	if !errors.Is(err, ErrWSLUnknown) || starts != 0 {
		t.Fatalf("error=%v WinGet starts=%d; unresolved timed-out feature queries must stop", err, starts)
	}
	if countWSLCall(runner.calls, "/Get-FeatureInfo /FeatureName:"+wslFeatures[0]) != 1 || !strings.Contains(log.String(), "timed_out=true") || !strings.Contains(log.String(), "final component=\""+wslFeatures[0]+"\" state=Unknown") {
		t.Fatalf("PowerShell/DISM timeout evidence is incomplete: calls=%v log=%s", runner.calls, log.String())
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestEnsureWSLWithPolicyCancellationSkipsRetryAndFallback(t *testing.T) {
	i, runner, _ := newWingetFixture(t)
	queuePowerShellFeature(runner, wslFeatures[0], powershellFeatureReply(wslFeatures[0], "Enabled"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.onCall = func(key string, args []string) {
		if key == "features" && strings.Contains(strings.ToLower(strings.Join(args, " ")), "get-windowsoptionalfeature") {
			cancel()
		}
	}
	starts := 0
	i.wingetRun = func(context.Context, string, []string, string) childProcessResult {
		starts++
		return childProcessResult{started: true, finished: false}
	}

	err := ensureWSLWithPolicy(ctx, Options{}, i, testWSLPolicy())
	if !errors.Is(err, context.Canceled) || starts != 0 {
		t.Fatalf("error=%v WinGet starts=%d; want immediate caller cancellation", err, starts)
	}
	if len(featureCallPositions(runner, wslFeatures[0])) != 1 || len(featureCallPositions(runner, wslFeatures[1])) != 0 || countWSLCall(runner.calls, "/Get-FeatureInfo") != 0 {
		t.Fatalf("cancellation continued into another query or fallback: %v", runner.calls)
	}
	requireNoOnlineOrEnableCommands(t, runner)
}

func TestWSLFeatureStateParserDistinguishesPendingAndRemovedStates(t *testing.T) {
	for _, test := range []struct {
		value        string
		want         wslFeatureState
		wantPending  bool
		wantDisabled bool
	}{
		{value: "Enabled", want: wslFeatureEnabled},
		{value: "Disabled", want: wslFeatureDisabled, wantDisabled: true},
		{value: "DisabledWithPayloadRemoved", want: wslFeatureDisabledWithPayloadRemoved, wantDisabled: true},
		{value: "EnablePending", want: wslFeatureEnablePending, wantPending: true},
		{value: "DisablePending", want: wslFeatureDisablePending, wantPending: true},
		{value: "Install Pending", want: wslFeatureInstallPending, wantPending: true},
		{value: "UninstallPending", want: wslFeatureUninstallPending, wantPending: true},
		{value: "NotPresent", want: wslFeatureNotPresent, wantDisabled: true},
		{value: "Removed", want: wslFeatureRemoved, wantDisabled: true},
		{value: "Staged", want: wslFeatureStaged, wantDisabled: true},
	} {
		t.Run(test.value, func(t *testing.T) {
			got := parseWSLFeatureState(test.value)
			if got != test.want || isPendingWSLFeature(got) != test.wantPending || featureNeedsEnable(got) != test.wantDisabled {
				t.Fatalf("state=%v pending=%v needs_enable=%v; want %v/%v/%v", got, isPendingWSLFeature(got), featureNeedsEnable(got), test.want, test.wantPending, test.wantDisabled)
			}
		})
	}
}

func TestDISMFeatureOutputRequiresExactCompleteEvidence(t *testing.T) {
	valid := dismFeatureReply(wslFeatures[1], "DisabledWithPayloadRemoved").output
	state, ok, err := parseDISMFeatureState([]byte(valid), wslFeatures[1])
	if err != nil || !ok || state != wslFeatureDisabledWithPayloadRemoved {
		t.Fatalf("valid DISM output: state=%v ok=%v err=%v", state, ok, err)
	}
	for _, output := range []string{
		"Feature Name : " + wslFeatures[1] + "\nState : Disabled\n",
		"Feature Name : " + wslFeatures[0] + "\nState : Disabled\nThe operation completed successfully.\n",
		"Feature Name : " + wslFeatures[1] + "\nState : Bogus\nThe operation completed successfully.\n",
	} {
		if _, ok, err := parseDISMFeatureState([]byte(output), wslFeatures[1]); err == nil || ok {
			t.Fatalf("incomplete or conflicting DISM output was accepted: %q", output)
		}
	}
}
