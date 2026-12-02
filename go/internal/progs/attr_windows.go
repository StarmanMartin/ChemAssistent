//go:build windows

package progs

import "syscall"

const (
	createNoWindow  = 0x08000000
	detachedProcess = 0x00000008
	newProcessGroup = syscall.CREATE_NEW_PROCESS_GROUP
)

// cmdLineAttr makes Windows start the process with exactly this command line (no re-quoting by Go).
func cmdLineAttr(line string) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CmdLine: line, CreationFlags: createNoWindow}
}

func hiddenAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{CreationFlags: createNoWindow} }

func detachedAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachedProcess | newProcessGroup | createNoWindow}
}
