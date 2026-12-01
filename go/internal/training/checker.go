package training

import (
	"fmt"
	"strings"
)

// CodeChecker decides whether the code of a tool call is well-formed Python
// (Python's ast.parse). Go never starts Python: the real checker runs in a
// Jupyter kernel (G3) and is passed in by the caller.
type CodeChecker interface {
	Check(code string) error
}

// NoCheck accepts every code.
type NoCheck struct{}

// Check implements CodeChecker.
func (NoCheck) Check(string) error { return nil }

// CheckerFunc adapts a function.
type CheckerFunc func(code string) error

// Check implements CodeChecker.
func (f CheckerFunc) Check(code string) error { return f(code) }

// StubChecker rejects code containing one of Reject (a stand-in for ast.parse
// in tests: the fixtures' broken code is known).
type StubChecker struct{ Reject []string }

// Check implements CodeChecker.
func (s StubChecker) Check(code string) error {
	for _, bad := range s.Reject {
		if strings.Contains(code, bad) {
			return fmt.Errorf("invalid syntax: %q", bad)
		}
	}
	return nil
}
