//go:build !linux && !windows

package setupai

import "errors"

// IsTerminal is false here: the key is never asked for.
func IsTerminal() bool { return false }

// ReadSecret is not available here.
func ReadSecret(string) (string, error) { return "", errors.New("no terminal input on this system") }
