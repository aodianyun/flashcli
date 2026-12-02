//go:build windows

package setup

import (
	"errors"
	"syscall"
	"testing"
)

func TestClassifyProcessOpenErrorDistinguishesMissingFromDenied(t *testing.T) {
	state, err := classifyProcessOpenError(windowsErrorInvalidParameter)
	if state != processActivityInactive || err != nil {
		t.Fatalf("missing process state=%v err=%v; want inactive", state, err)
	}
	state, err = classifyProcessOpenError(syscall.ERROR_ACCESS_DENIED)
	if state != processActivityUnknown || !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatalf("access denied state=%v err=%v; want unknown with access error", state, err)
	}
}

func TestClassifyProcessObservationPreservesUnknownAndPIDReuse(t *testing.T) {
	cases := []struct {
		name       string
		actual     int64
		waitResult uintptr
		timeErr    error
		waitErr    error
		want       processActivityState
	}{
		{name: "active", actual: 42, waitResult: waitTimeout, want: processActivityActive},
		{name: "exited", actual: 42, waitResult: waitObject0, want: processActivityInactive},
		{name: "pid reused", actual: 99, waitResult: waitTimeout, want: processActivityInactive},
		{name: "creation time query failed", actual: 42, timeErr: errors.New("query failed"), want: processActivityUnknown},
		{name: "wait failed", actual: 42, waitErr: errors.New("wait failed"), want: processActivityUnknown},
		{name: "creation time missing", want: processActivityUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := classifyProcessObservation(42, tc.actual, tc.waitResult, tc.timeErr, tc.waitErr)
			if got != tc.want {
				t.Fatalf("state=%v err=%v; want %v", got, err, tc.want)
			}
			wantErr := tc.waitErr
			if wantErr == nil {
				wantErr = tc.timeErr
			}
			if wantErr != nil && !errors.Is(err, wantErr) {
				t.Fatalf("error=%v; want %v", err, wantErr)
			}
		})
	}
}
