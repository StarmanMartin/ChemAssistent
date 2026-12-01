// Package keyring stores the app's secrets in the system keyring, like
// keystore.py: the freedesktop Secret Service over D-Bus on Linux (schema
// edu.kit.chem-assistent, attribute key=<name>, items interoperable with
// libsecret/Python), generic credentials of the Credential Manager on Windows.
package keyring

import (
	"errors"
	"time"
)

const (
	// Schema is the libsecret schema name; every secret is one item with the attribute key=<name>.
	Schema = "edu.kit.chem-assistent"
	// TargetPrefix: Credential Manager target names are ChemAssistent/<name>.
	TargetPrefix = "ChemAssistent/"
)

// Timeouts as in keystore.py. Variables so tests can shorten them.
var (
	// Timeout is long enough to type the password when the keyring asks to be unlocked.
	Timeout = 120 * time.Second
	// ProbeTimeout: connecting to the Secret Service and finding its default keyring.
	ProbeTimeout = 10 * time.Second
)

// Error is the keyring is missing or did not store or return a secret (KeystoreError).
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errorf(msg string) *Error { return &Error{Msg: msg} }

// ErrStillLocked is returned by ReadAll for items found only locked: a dismissed
// unlock prompt is no error for the Secret Service, the items just stay locked.
var ErrStillLocked = errors.New("the keyring is still locked")

// Store is the interface both backends implement.
type Store interface {
	Read(key string) (string, error)
	ReadAll(keys []string) (map[string]string, error)
	Write(key, value, label string) error
	Delete(key string) error
	Close() error
}
