// Package keystoretest holds the in-memory keyring tests put behind package
// keystore (port of conftest.py's FakeKeyring).
package keystoretest

import (
	"sync"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
)

// Fake is keystore.Backend in memory.
type Fake struct {
	mu         sync.Mutex
	secrets    map[string]string
	fail       bool // every call returns a keystore error ("the keyring is locked")
	onRead     func()
	readAllErr error
	reads      int
	writes     int
}

// NewFake is an empty keyring.
func NewFake() *Fake { return &Fake{secrets: map[string]string{}} }

// Install puts a new Fake behind keystore for the test.
func Install(t testing.TB) *Fake {
	t.Helper()
	f := NewFake()
	t.Cleanup(keystore.UseBackend(f))
	return f
}

// NoKeyring simulates a system without a keyring for the test.
func NoKeyring(t testing.TB) {
	t.Helper()
	t.Cleanup(keystore.UseNone("no Secret Service"))
}

func (f *Fake) Name() string { return "fake" }

func (f *Fake) check() error {
	if f.fail {
		return keystore.Errorf("the keyring is locked")
	}
	return nil
}

// Secrets is a copy of what the keyring holds.
func (f *Fake) Secrets() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.secrets))
	for k, v := range f.secrets {
		out[k] = v
	}
	return out
}

// Set stores a value directly (as another program would).
func (f *Fake) Set(key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[key] = value
}

// Reads is the number of ReadAll calls.
func (f *Fake) Reads() int { f.mu.Lock(); defer f.mu.Unlock(); return f.reads }

// Writes is the number of Write and Delete calls.
func (f *Fake) Writes() int { f.mu.Lock(); defer f.mu.Unlock(); return f.writes }

// SetFail makes every call return a keystore error ("the keyring is locked").
func (f *Fake) SetFail(fail bool) { f.mu.Lock(); f.fail = fail; f.mu.Unlock() }

// SetOnRead sets a function that runs first in every ReadAll (e.g. waits like
// an unlock prompt); nil removes it.
func (f *Fake) SetOnRead(hook func()) { f.mu.Lock(); f.onRead = hook; f.mu.Unlock() }

// SetReadAllError makes ReadAll return err (a bug in the backend); nil undoes it.
func (f *Fake) SetReadAllError(err error) { f.mu.Lock(); f.readAllErr = err; f.mu.Unlock() }

func (f *Fake) Read(key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(); err != nil {
		return "", err
	}
	return f.secrets[key], nil
}

func (f *Fake) ReadAll(keys []string) (map[string]string, error) {
	f.mu.Lock()
	f.reads++
	hook, fail, broken := f.onRead, f.fail, f.readAllErr
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if broken != nil {
		return nil, broken
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if fail {
		return nil, keystore.Errorf("the keyring is locked")
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := f.secrets[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (f *Fake) Write(key, value, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if err := f.check(); err != nil {
		return err
	}
	f.secrets[key] = value
	return nil
}

func (f *Fake) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if err := f.check(); err != nil {
		return err
	}
	delete(f.secrets, key)
	return nil
}
