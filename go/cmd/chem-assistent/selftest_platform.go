package main

// platformCheck is one platform-specific step of the `self-test` subcommand (see selftest.go, which
// runs cross-platform checks and then every platformChecks() entry and reports each by name).
type platformCheck struct {
	Name string
	Run  func() error
}
