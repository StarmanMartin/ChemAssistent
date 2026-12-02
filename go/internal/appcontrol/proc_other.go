//go:build !windows

package appcontrol

import "errors"

// The PID-file mode is Windows only; these are never used on Linux (systemd) and exist so that the
// Windows rules can be tested everywhere with injected functions.
func alive(pid int) bool { return false }

func kill(pid int) error { return errors.New("the PID-file mode is Windows only") }
