//go:build !windows

package config

import (
	"os"
	"syscall"
)

// lockFile locks the open file exclusively without waiting; an error while
// another open file holds the lock (also one of this process: flock is per
// open file description, as in Python).
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }

func unlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
