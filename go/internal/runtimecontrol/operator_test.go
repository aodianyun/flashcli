package runtimecontrol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSetupOperatorHelperProcess is not a real test: it is the child process
// that SetupOperator launches in the operator tests.
func TestSetupOperatorHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_SETUP_HELPER") != "1" {
		return
	}
	fmt.Printf("ARGS %s\n", strings.Join(flagArgs(), " "))
	if args := flagArgs(); len(args) > 0 && args[0] == "refresh-device-id" && os.Getenv("GO_SETUP_HELPER_NO_REFRESH_MARKER") != "1" {
		changed := os.Getenv("GO_SETUP_HELPER_CHANGED")
		if changed == "" {
			changed = "false"
		}
		fmt.Printf("DEVICE_ID_REFRESH changed=%s\n", changed)
	}
	fmt.Println("PHASE preparing 2 starting")
	fmt.Println("[2/4] Installing flashserver ...")
	fmt.Println("download flashserver-linux-amd64")
	fmt.Println("PHASE done 100 complete")
	if code := os.Getenv("GO_SETUP_HELPER_EXIT"); code != "" {
		n, _ := strconv.Atoi(code)
		os.Exit(n)
	}
	if os.Getenv("GO_SETUP_HELPER_FAIL") == "1" {
		os.Exit(2)
	}
	os.Exit(0)
}

func flagArgs() []string {
	// os.Args minus the test-run flags, up to and including "--".
	for i, arg := range os.Args {
		if arg == "--" {
			return os.Args[i+1:]
		}
	}
	return os.Args[1:]
}

func helperOperator(log *bytes.Buffer) *SetupOperator {
	return &SetupOperator{
		SetupPath:  os.Args[0],
		PrefixArgs: []string{"-test.run=TestSetupOperatorHelperProcess", "--"},
		Log:        log,
	}
}

func TestSetupOperatorUnsupportedWithoutPath(t *testing.T) {
	op := &SetupOperator{}
	if err := op.Install(context.Background(), nil); !errors.Is(err, errInstallUnsupported) {
		t.Fatalf("Install error = %v, want errInstallUnsupported", err)
	}
}

func TestSetupOperatorMissingBinary(t *testing.T) {
	op := &SetupOperator{SetupPath: filepath.Join(t.TempDir(), "missing-setup")}
	err := op.Install(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "start flashserver-setup") {
		t.Fatalf("Install error = %v, want a start error", err)
	}
}

func TestSetupOperatorReportsFailure(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	t.Setenv("GO_SETUP_HELPER_FAIL", "1")
	op := helperOperator(&bytes.Buffer{})
	var got []Progress
	err := op.Install(context.Background(), func(p Progress) { got = append(got, p) })
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(got) == 0 || got[len(got)-1].Phase != PhaseFailed {
		t.Fatalf("progress = %+v", got)
	}
}

func TestSetupOperatorRebootRequired(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	t.Setenv("GO_SETUP_HELPER_EXIT", "3")
	op := helperOperator(&bytes.Buffer{})
	err := op.Install(context.Background(), nil)
	if !errors.Is(err, ErrRebootRequired) {
		t.Fatalf("err = %v, want ErrRebootRequired", err)
	}
}

func TestSetupOperatorRefreshDeviceIDInvokesPreviewAndConfirmedSubcommands(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	t.Setenv("GO_SETUP_HELPER_CHANGED", "true")
	var log bytes.Buffer
	op := helperOperator(&log)
	op.BaseArgs = []string{"--agent-managed", "--no-lock", "--backend", "native"}
	changed, err := op.PreviewRefreshDeviceID(context.Background())
	if err != nil {
		t.Fatalf("PreviewRefreshDeviceID: %v", err)
	}
	if !changed {
		t.Fatal("preview changed = false, want true")
	}
	wantPreview := "ARGS refresh-device-id --preview --agent-managed --no-lock --backend native"
	if !strings.Contains(log.String(), wantPreview) {
		t.Fatalf("setup args missing %q:\n%s", wantPreview, log.String())
	}
	log.Reset()
	changed, err = op.RefreshDeviceID(context.Background(), nil)
	if err != nil {
		t.Fatalf("RefreshDeviceID: %v", err)
	}
	if !changed {
		t.Fatal("refresh changed = false, want true")
	}
	want := "ARGS refresh-device-id --yes --agent-managed --no-lock --backend native"
	if !strings.Contains(log.String(), want) {
		t.Fatalf("setup args missing %q:\n%s", want, log.String())
	}
}

func TestSetupOperatorRefreshDeviceIDUnchanged(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	t.Setenv("GO_SETUP_HELPER_CHANGED", "false")
	op := helperOperator(&bytes.Buffer{})
	changed, err := op.RefreshDeviceID(context.Background(), nil)
	if err != nil {
		t.Fatalf("RefreshDeviceID: %v", err)
	}
	if changed {
		t.Fatal("unchanged refresh reported a change")
	}
}

func TestSetupOperatorRefreshDeviceIDReportsMissingMarkerAsUnsupported(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	t.Setenv("GO_SETUP_HELPER_NO_REFRESH_MARKER", "1")
	op := helperOperator(&bytes.Buffer{})
	if _, err := op.PreviewRefreshDeviceID(context.Background()); !errors.Is(err, errRefreshUnsupported) {
		t.Fatalf("preview missing marker error = %v, want errRefreshUnsupported", err)
	}
	if _, err := op.RefreshDeviceID(context.Background(), nil); !errors.Is(err, errRefreshUnsupported) {
		t.Fatalf("refresh missing marker error = %v, want errRefreshUnsupported", err)
	}
	empty := &SetupOperator{}
	if _, err := empty.PreviewRefreshDeviceID(context.Background()); !errors.Is(err, errInstallUnsupported) {
		t.Fatalf("preview without setup path error = %v, want errInstallUnsupported", err)
	}
	if _, err := empty.RefreshDeviceID(context.Background(), nil); !errors.Is(err, errInstallUnsupported) {
		t.Fatalf("refresh without setup path error = %v, want errInstallUnsupported", err)
	}
}

func TestParseDeviceIDRefreshResult(t *testing.T) {
	cases := []struct {
		line    string
		changed bool
		ok      bool
	}{
		{"DEVICE_ID_REFRESH changed=true", true, true},
		{"  DEVICE_ID_REFRESH changed=false  ", false, true},
		{"DEVICE_ID_REFRESH changed=1", true, true},
		{"DEVICE_ID_REFRESH changed=0", false, true},
		{"DEVICE_ID_REFRESH changed=maybe", false, false},
		{"other output", false, false},
	}
	for _, tc := range cases {
		changed, ok := parseDeviceIDRefreshResult(tc.line)
		if ok != tc.ok || (ok && changed != tc.changed) {
			t.Fatalf("parseDeviceIDRefreshResult(%q) = %v, %v; want %v, %v", tc.line, changed, ok, tc.changed, tc.ok)
		}
	}
}

func TestParseSetupProgress(t *testing.T) {
	cases := []struct {
		line    string
		ok      bool
		phase   string
		percent int
	}{
		{"PHASE downloading 30 fetching", true, PhaseDownload, 30},
		{"PHASE installing 20", true, PhaseInstall, 20},
		{"[3/8] Starting flashserver ... ok", true, PhaseStart, 37},
		{"[8/8] Checking health ...", true, PhaseHealth, 100},
		{"download flashserver-linux-amd64", true, PhaseDownload, 20},
		{"DONE 0", true, PhaseDone, 100},
		{"unrelated output", false, "", 0},
		{"", false, "", 0},
	}
	for _, tc := range cases {
		got, ok := ParseSetupProgress(tc.line)
		if ok != tc.ok {
			t.Fatalf("%q: ok = %v", tc.line, ok)
		}
		if !ok {
			continue
		}
		if got.Phase != tc.phase || got.Percent != tc.percent {
			t.Fatalf("%q = %+v, want %s %d", tc.line, got, tc.phase, tc.percent)
		}
	}
}
