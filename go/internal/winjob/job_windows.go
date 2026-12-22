//go:build windows

// Package winjob wraps Windows Job Objects for process-tree ownership. A job
// with killOnClose guarantees that stopping an owner (or the owner crashing)
// terminates every descendant process it started.
package winjob

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInfoClass = 9
	jobObjectLimitKillOnClose       = 0x00002000
	processSetQuota                 = 0x0100
	processTerminate                = 0x0001
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW    = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJob   = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob  = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject  = kernel32.NewProc("TerminateJobObject")
	procQueryInformationJob = kernel32.NewProc("QueryInformationJobObject")
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	_                       uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	_                       uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// Job owns a Windows Job Object handle.
type Job struct {
	mu     sync.Mutex
	handle uintptr
}

// New creates an anonymous job object. When killOnClose is true, closing the
// last handle terminates all processes still assigned to the job.
func New(killOnClose bool) (*Job, error) {
	handle, _, err := procCreateJobObjectW.Call(0, 0)
	if handle == 0 {
		if err == syscall.Errno(0) {
			err = errors.New("CreateJobObjectW failed")
		}
		return nil, fmt.Errorf("create job object: %w", err)
	}
	j := &Job{handle: handle}
	if killOnClose {
		var info jobObjectExtendedLimitInformation
		info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnClose
		ok, _, setErr := procSetInformationJob.Call(
			j.handle,
			jobObjectExtendedLimitInfoClass,
			uintptr(unsafe.Pointer(&info)),
			unsafe.Sizeof(info),
		)
		if ok == 0 {
			_ = j.Close()
			if setErr == syscall.Errno(0) {
				setErr = errors.New("SetInformationJobObject failed")
			}
			return nil, fmt.Errorf("configure job object: %w", setErr)
		}
	}
	return j, nil
}

// Assign adds a process (and any children it later creates) to the job.
func (j *Job) Assign(pid int) error {
	if j == nil {
		return errors.New("job is nil")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return errors.New("job is closed")
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d for job assignment: %w", pid, err)
	}
	defer syscall.CloseHandle(proc)
	ok, _, assignErr := procAssignProcessToJob.Call(j.handle, uintptr(proc))
	if ok == 0 {
		if assignErr == syscall.Errno(0) {
			assignErr = errors.New("AssignProcessToJobObject failed")
		}
		return fmt.Errorf("assign process %d to job: %w", pid, assignErr)
	}
	return nil
}

// Terminate terminates every process currently in the job.
func (j *Job) Terminate() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	ok, _, err := procTerminateJobObject.Call(j.handle, 1)
	if ok == 0 {
		if err == syscall.Errno(0) {
			err = errors.New("TerminateJobObject failed")
		}
		return fmt.Errorf("terminate job: %w", err)
	}
	return nil
}

// Close releases the job handle. With killOnClose, remaining descendants are
// terminated when the last handle is closed.
func (j *Job) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	handle := j.handle
	j.handle = 0
	return syscall.CloseHandle(syscall.Handle(handle))
}
