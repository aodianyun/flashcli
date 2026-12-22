package setup

import (
	"errors"
	"fmt"
	"syscall"
)

const (
	waitObject0                                = 0x00000000
	waitFailed                                 = 0xffffffff
	waitTimeout                                = 0x00000102
	windowsErrorInvalidParameter syscall.Errno = 87
)

// classifyProcessOpenError maps a process-open failure to the shared activity
// contract: a vanished process is inactive, anything else stays unknown.
func classifyProcessOpenError(err error) (processActivityState, error) {
	if errors.Is(err, windowsErrorInvalidParameter) {
		return processActivityInactive, nil
	}
	return processActivityUnknown, err
}

// classifyProcessObservation is the pure state machine behind the Windows
// process-activity adapter. It accepts explicit observed facts and errors.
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
