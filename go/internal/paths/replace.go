package paths

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

// ReplaceWait is how long Replace keeps trying on Windows while another reader holds the target open.
var ReplaceWait = 2 * time.Second

// Replace is os.Rename for the atomic "write a temp file, then rename it over the target" pattern.
// On Windows a rename over a file fails with ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION while
// any process has that file open (Go and Python open files without FILE_SHARE_DELETE) — e.g. the
// settings reading config.json while the app saves it. Replace then tries again for up to
// ReplaceWait (like Go's own cmd/internal/robustio). Elsewhere it is os.Rename.
func Replace(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	deadline := time.Now().Add(ReplaceWait)
	for delay := 5 * time.Millisecond; transientRename(err) && time.Now().Before(deadline); delay = min(2*delay, 100*time.Millisecond) {
		time.Sleep(delay)
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
	}
	return err
}

// transientRename: ERROR_ACCESS_DENIED (5) or ERROR_SHARING_VIOLATION (32), which another open
// handle causes on Windows.
func transientRename(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == 5 || errno == 32)
}
