//go:build !windows

package mcp

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive: the process exists and is no zombie.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	text := string(data)
	if i := strings.LastIndexByte(text, ')'); i > 0 && len(text) > i+2 {
		return text[i+2] != 'Z'
	}
	return true
}

func waitGone(t *testing.T, pid int, what string) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if !alive(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("%s (pid %d) is still running", what, pid)
}

// spawnSleeper starts a child of the fake server (same process group) and returns its pid.
func spawnSleeper() int {
	exe, _ := os.Executable()
	p, err := os.StartProcess(exe, []string{exe}, &os.ProcAttr{
		Env: append(os.Environ(), fakeEnv+"=sleeper"), Files: []*os.File{nil, nil, os.Stderr}, Sys: &syscall.SysProcAttr{},
	})
	if err != nil {
		return -1
	}
	return p.Pid
}
