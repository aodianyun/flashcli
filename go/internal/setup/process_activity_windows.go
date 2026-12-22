//go:build windows

package setup

import (
	"errors"
	"fmt"
	"syscall"
)

var waitForSingleObjectProcess = syscall.NewLazyDLL("kernel32.dll").NewProc("WaitForSingleObject")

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
