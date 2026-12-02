//go:build windows

package setup

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	user32WSLIdentity           = syscall.NewLazyDLL("user32.dll")
	getShellWindowWSLIdentity   = user32WSLIdentity.NewProc("GetShellWindow")
	getWindowProcessWSLIdentity = user32WSLIdentity.NewProc("GetWindowThreadProcessId")
)

const processQueryLimitedInformation = 0x1000

func currentAndInteractiveUserSIDs() (string, string, error) {
	currentHandle, err := syscall.GetCurrentProcess()
	if err != nil {
		return "", "", fmt.Errorf("get setup process handle: %w", err)
	}
	current, err := tokenSID(currentHandle)
	if err != nil {
		return "", "", fmt.Errorf("read setup process SID: %w", err)
	}

	shell, _, _ := getShellWindowWSLIdentity.Call()
	if shell == 0 {
		return current, "", fmt.Errorf("the interactive Windows shell could not be identified")
	}
	var pid uint32
	thread, _, _ := getWindowProcessWSLIdentity.Call(shell, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 || pid == 0 {
		return current, "", fmt.Errorf("the interactive Windows shell process could not be identified")
	}
	process, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return current, "", fmt.Errorf("open the interactive Windows shell process: %w", err)
	}
	defer syscall.CloseHandle(process)
	interactive, err := tokenSID(process)
	if err != nil {
		return current, "", fmt.Errorf("read interactive Windows user SID: %w", err)
	}
	return current, interactive, nil
}

func tokenSID(process syscall.Handle) (string, error) {
	var token syscall.Token
	if err := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String()
}
