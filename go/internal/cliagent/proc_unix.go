//go:build !windows

package cliagent

import (
	"os/exec"
	"syscall"
	"time"
)

// ownGroup starts the CLI in its own process group (Python's
// start_new_session), so that Cancel ends it together with the bridge and
// everything else it started.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree ends the whole process group of pid: SIGTERM, and SIGKILL if
// something is still there after a moment.
func killTree(pid int) {
	if pid <= 0 {
		return
	}
	if syscall.Kill(-pid, syscall.SIGTERM) != nil {
		return // no such group (any more)
	}
	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		if syscall.Kill(-pid, 0) != nil {
			return
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func hideWindow(*exec.Cmd) {}
