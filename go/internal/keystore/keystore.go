// Package keystore is the system keyring, where package config keeps the
// app's secrets (port of keystore.py).
//
// Linux: the freedesktop Secret Service over D-Bus (GNOME Keyring, KWallet),
// with an encrypted session like libsecret's; Windows: generic credentials of
// the Credential Manager. Without either, Available() is false and config
// keeps the secrets in config.json (0600). Nothing is opened before the first
// call. No call blocks for good: every keyring call has a timeout.
//
// A test binary never reaches the real keyring: unless the private-bus
// wrapper (run-private.sh) set CHEMASSISTENT_PRIVATE_BUS=1, the platform
// backend refuses to open (see keystoretest for the in-memory fake).
package keystore

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// Schema is the libsecret schema; every secret is one item with the attribute key=<name>.
	Schema = "edu.kit.chem-assistent"
	// TargetPrefix: Credential Manager target names are ChemAssistent/<name>.
	TargetPrefix = "ChemAssistent/"
	// PrivateBusEnv is set (to "1") only by run-private.sh, inside a private session bus.
	PrivateBusEnv = "CHEMASSISTENT_PRIVATE_BUS"
	// StillLockedText is the error text for items found only locked.
	StillLockedText = "the keyring is still locked"
)

// Timeouts as in keystore.py (variables: tests shorten them).
var (
	// Timeout is long enough to type the password when the keyring asks to be unlocked.
	Timeout = 120 * time.Second
	// ProbeTimeout: connecting to the Secret Service and finding its default keyring.
	ProbeTimeout = 10 * time.Second
	// ProbeRetry: after a failed probe, look again at most this often (the user
	// service may start before the keyring daemon is on the bus).
	ProbeRetry = 60 * time.Second
)

// Error is KeystoreError: the keyring is missing or did not store or return a secret.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Errorf makes an *Error.
func Errorf(format string, args ...any) *Error { return &Error{Msg: fmt.Sprintf(format, args...)} }

// Backend is one keyring. Calls may wait for an unlock prompt (up to Timeout)
// and return *Error.
type Backend interface {
	Name() string
	// Read is the secret of one key, "" when the keyring has none.
	Read(key string) (string, error)
	// ReadAll returns the secrets among keys that the keyring has.
	ReadAll(keys []string) (map[string]string, error)
	Write(key, value, label string) error
	// Delete removes a key; a key that is not there is no error.
	Delete(key string) error
}

var (
	mu       sync.Mutex
	probed   bool    // the opener ran (successfully or not)
	store    Backend // the backend, nil after a failed probe
	problem  string
	failedAt time.Time
	// permanent: a failure is never probed again (tests: a system without a keyring).
	permanent bool
	opener    = openPlatform
)

func openPlatform() (Backend, error) {
	if testing.Testing() && (os.Getenv(PrivateBusEnv) != "1" || !privateBus()) {
		return nil, Errorf("tests never use the real keyring")
	}
	return openSystem()
}

// privateBus: on Linux the session bus must be one that dbus-run-session made
// (/tmp/dbus-…), never the user's (/run/user/…), even when the variable is set.
func privateBus() bool {
	if runtime.GOOS == "windows" {
		return true
	}
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	return strings.Contains(addr, "/tmp/dbus-") && !strings.Contains(addr, "/run/user/")
}

// Get is backend(): the keyring of this system, or nil. It is found once per
// process; after a failure it is looked for again every ProbeRetry.
func Get() Backend {
	mu.Lock()
	defer mu.Unlock()
	if !probed || (store == nil && !permanent && time.Since(failedAt) >= ProbeRetry) {
		b, err := opener()
		probed = true
		if err != nil {
			store, failedAt = nil, time.Now()
			problem = err.Error()
			if problem == "" {
				problem = "no keyring"
			}
			slog.Info("No system keyring; secrets stay in config.json.", "reason", problem)
		} else {
			store, problem = b, ""
		}
	}
	return store
}

// Available reports whether there is a keyring.
func Available() bool { return Get() != nil }

// Problem is why there is no keyring ("" when there is one).
func Problem() string {
	if Available() {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	return problem
}

// Name names the keyring backend ("" without one).
func Name() string {
	if b := Get(); b != nil {
		return b.Name()
	}
	return ""
}

func require() (Backend, error) {
	b := Get()
	if b == nil {
		mu.Lock()
		defer mu.Unlock()
		return nil, Errorf("no system keyring: %s", problem)
	}
	return b, nil
}

// Read is the secret key, "" when the keyring has none.
func Read(key string) (string, error) {
	b, err := require()
	if err != nil {
		return "", err
	}
	return b.Read(key)
}

// ReadAll returns the secrets among keys that the keyring has.
func ReadAll(keys []string) (map[string]string, error) {
	b, err := require()
	if err != nil {
		return nil, err
	}
	return b.ReadAll(keys)
}

// Write stores value under key ("" deletes it).
func Write(key, value, label string) error {
	b, err := require()
	if err != nil {
		return err
	}
	if value != "" {
		return b.Write(key, value, label)
	}
	return b.Delete(key)
}

// Delete removes key.
func Delete(key string) error {
	b, err := require()
	if err != nil {
		return err
	}
	return b.Delete(key)
}

// --- test hooks (used by keystoretest and this package's tests) ---

// SetOpener replaces the function that opens the platform backend and forgets
// the probe state; the returned function restores both.
func SetOpener(f func() (Backend, error)) (restore func()) {
	mu.Lock()
	defer mu.Unlock()
	savedOpener, savedProbed, savedStore, savedProblem, savedFailed, savedPermanent := opener, probed, store, problem, failedAt, permanent
	opener, probed, store, problem, failedAt, permanent = f, false, nil, "", time.Time{}, false
	return func() {
		mu.Lock()
		defer mu.Unlock()
		opener, probed, store, problem, failedAt, permanent = savedOpener, savedProbed, savedStore, savedProblem, savedFailed, savedPermanent
	}
}

// UseBackend makes b the probed keyring; the returned function restores the state.
func UseBackend(b Backend) (restore func()) {
	restore = SetOpener(openPlatform)
	mu.Lock()
	probed, store, problem = true, b, ""
	mu.Unlock()
	return restore
}

// UseNone simulates a system without a keyring (never probed again).
func UseNone(why string) (restore func()) {
	restore = SetOpener(openPlatform)
	mu.Lock()
	probed, store, problem, failedAt, permanent = true, nil, why, time.Now(), true
	mu.Unlock()
	return restore
}
