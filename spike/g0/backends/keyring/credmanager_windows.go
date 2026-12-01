//go:build windows

package keyring

import (
	"errors"
	"fmt"
	"unicode/utf16"

	"github.com/danieljoos/wincred"
)

// maxBlob is CRED_MAX_CREDENTIAL_BLOB_SIZE (5*512).
const maxBlob = 5 * 512

// CredentialManager is the Windows Credential Manager: generic credentials
// ChemAssistent/<key>, UTF-16-LE blob (like keystore.py and cmdkey).
type CredentialManager struct{}

// OpenStore returns the platform's keyring.
func OpenStore() (Store, error) { return &CredentialManager{}, nil }

func (*CredentialManager) Close() error { return nil }

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

func fromUTF16le(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func (*CredentialManager) Read(key string) (string, error) {
	cred, err := wincred.GetGenericCredential(TargetPrefix + key)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return "", nil
		}
		return "", errorf(fmt.Sprintf("could not read %s: %v", key, err))
	}
	return fromUTF16le(cred.CredentialBlob), nil
}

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
		return errorf(key + " is too long for the Credential Manager")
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
	return errorf(fmt.Sprintf("could not store %s: %v", key, last))
}

func (*CredentialManager) Delete(key string) error {
	cred, err := wincred.GetGenericCredential(TargetPrefix + key)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return errorf(fmt.Sprintf("could not delete %s: %v", key, err))
	}
	if err := cred.Delete(); err != nil && !errors.Is(err, wincred.ErrElementNotFound) {
		return errorf(fmt.Sprintf("could not delete %s: %v", key, err))
	}
	return nil
}
