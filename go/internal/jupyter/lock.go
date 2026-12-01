package jupyter

import (
	"path/filepath"
	"sync"
	"time"
)

// Lock is a mutex that can also be tried with a timeout (Python's Lock.acquire(timeout=...)).
type Lock struct{ ch chan struct{} }

func newLock() *Lock { return &Lock{ch: make(chan struct{}, 1)} }

// Lock waits until the lock is free.
func (l *Lock) Lock() { l.ch <- struct{}{} }

// Unlock releases it.
func (l *Lock) Unlock() { <-l.ch }

// TryLock takes the lock if it is free within d.
func (l *Lock) TryLock(d time.Duration) bool {
	select {
	case l.ch <- struct{}{}:
		return true
	default:
	}
	if d <= 0 {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case l.ch <- struct{}{}:
		return true
	case <-t.C:
		return false
	}
}

var (
	locks      = map[string]*Lock{}
	locksGuard sync.Mutex
)

// FolderLock is the one lock per local exchange folder: the window's bridge and the job watcher's
// must not sync the same folder at the same time.
func FolderLock(localDir string) *Lock {
	key := localDir
	if abs, err := filepath.Abs(localDir); err == nil {
		key = abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			key = real
		}
	}
	locksGuard.Lock()
	defer locksGuard.Unlock()
	l, ok := locks[key]
	if !ok {
		l = newLock()
		locks[key] = l
	}
	return l
}
