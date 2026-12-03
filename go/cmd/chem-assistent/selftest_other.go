//go:build !windows

package main

// platformChecks are the checks of this platform's own parts (selftest_windows.go has the Windows ones).
// Linux has none besides the common ones: the keyring (Secret Service) is checked with --real-keyring.
func platformChecks() []platformCheck { return nil }
