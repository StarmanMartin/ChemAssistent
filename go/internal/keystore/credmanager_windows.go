//go:build windows

package keystore

import (
	"errors"

	"github.com/danieljoos/wincred"
)

// maxBlob is CRED_MAX_CREDENTIAL_BLOB_SIZE (5*512).
const maxBlob = 5 * 512

// CredentialManager is the Windows Credential Manager: generic credentials
// ChemAssistent/<key>, UTF-16-LE blob (like keystore.py and cmdkey).
type CredentialManager struct{}

func openSystem() (Backend, error) { return &CredentialManager{}, nil }

// Name implements Backend.
func (*CredentialManager) Name() string { return "Windows Credential Manager" }

func (*CredentialManager) Read(key string) (string, error) {
	cred, err := wincred.GetGenericCredential(TargetPrefix + key)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return "", nil
		}
		return "", Errorf("could not read %s: %v", key, err)
	}
	return fromUTF16le(cred.CredentialBlob), nil
}

// ReadAll: local calls without D-Bus, one per key is cheap.
func (c *CredentialManager) ReadAll(keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		v, err := c.Read(k)
		if err != nil {
			return nil, err
		}
		if v != "" {
			out[k] = v
		}
	}
	return out, nil
}

func (*CredentialManager) Write(key, value, label string) error {
	blob := utf16le(value)
	if len(blob) > maxBlob {
		return Errorf("%s is too long for the Credential Manager", key)
	}
	var last error
	// Roams with a roaming profile like config.json in %APPDATA%; where a policy
	// refuses it, this computer only.
	for _, persist := range []wincred.CredentialPersistence{wincred.PersistEnterprise, wincred.PersistLocalMachine} {
		cred := wincred.NewGenericCredential(TargetPrefix + key)
		cred.CredentialBlob = blob
		cred.Comment = label
		cred.UserName = key
		cred.Persist = persist
		if last = cred.Write(); last == nil {
			return nil
		}
	}
	// E.g. ERROR_NO_SUCH_LOGON_SESSION: a network logon (SSH) has no credential set.
	return Errorf("could not store %s: %v", key, last)
}

func (*CredentialManager) Delete(key string) error {
	cred, err := wincred.GetGenericCredential(TargetPrefix + key)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return Errorf("could not delete %s: %v", key, err)
	}
	if err := cred.Delete(); err != nil && !errors.Is(err, wincred.ErrElementNotFound) {
		return Errorf("could not delete %s: %v", key, err)
	}
	return nil
}
