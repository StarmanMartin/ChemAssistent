//go:build windows

package appcontrol

import (
	"golang.org/x/sys/windows"
)

// alive: a running process whose image is the app (process ids get reused). A process whose image
// cannot be read counts as the app (app_control._pid_alive).
func alive(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if windows.GetExitCodeProcess(handle, &code) != nil || code != 259 { // STILL_ACTIVE
		return false
	}
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(handle, 0, &buf[0], &size) != nil {
		return true
	}
	return IsAppImage(windows.UTF16ToString(buf[:size]))
}

// kill is TerminateProcess (app_control: os.kill on Windows).
func kill(pid int) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.TerminateProcess(handle, 1)
}
