//go:build !windows

package progs

import "syscall"

// cmdLineAttr is Windows only (nil: Command uses exec.Command).
func cmdLineAttr(string) *syscall.SysProcAttr { return nil }

func hiddenAttr() *syscall.SysProcAttr { return nil }

func detachedAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
