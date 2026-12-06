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
	if err := op.Install(context.Background(), nil); !errors.Is(err, errUpgradeUnsupported) {
		t.Fatalf("Install error = %v, want errUpgradeUnsupported", err)
	}
	if err := op.Upgrade(context.Background(), UpgradeRequest{}, nil); !errors.Is(err, errUpgradeUnsupported) {
		t.Fatalf("Upgrade error = %v, want errUpgradeUnsupported", err)
	}
}

func TestSetupOperatorMissingBinary(t *testing.T) {
	op := &SetupOperator{SetupPath: filepath.Join(t.TempDir(), "missing-setup")}
	err := op.Install(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "start flashserver-setup") {
		t.Fatalf("Install error = %v, want a start error", err)
	}
}

func TestSetupOperatorUpgrade(t *testing.T) {
	t.Setenv("GO_WANT_SETUP_HELPER", "1")
	var log bytes.Buffer
	op := helperOperator(&log)
	var got []Progress
	err := op.Upgrade(context.Background(), UpgradeRequest{Version: "1.0.14", AllowDowngrade: true}, func(p Progress) {
		got = append(got, p)
	})
	if err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, log.String())
	}
	if !strings.Contains(log.String(), "--target-version 1.0.14") || !strings.Contains(log.String(), "--allow-downgrade") {
		t.Fatalf("setup args missing target/downgrade:\n%s", log.String())
	}
	if len(got) == 0 || got[len(got)-1].Phase != PhaseDone || got[len(got)-1].Percent != 100 {
		t.Fatalf("progress = %+v", got)
	}
	var sawDownload bool
	for _, p := range got {
		if p.Phase == PhaseDownload {
			sawDownload = true
		}
	}
	if !sawDownload {
		t.Fatalf("no download progress: %+v", got)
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
