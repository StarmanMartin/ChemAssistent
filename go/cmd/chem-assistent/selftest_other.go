//go:build !windows

package main

// platformChecks: the Windows bundle has its own checks (selftest_windows.go); Linux has none beyond
// the cross-platform ones.
func platformChecks() []platformCheck { return nil }
