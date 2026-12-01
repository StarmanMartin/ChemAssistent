//go:build windows

package keystore

import (
	"os"
	"testing"
)

// Writes into the real Credential Manager (ChemAssistent/test_*), so only on request.
func TestCredentialManagerRoundTrip(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_REAL_KEYRING_TEST") != "1" {
		t.Skip("set CHEMASSISTENT_REAL_KEYRING_TEST=1 to use the real Credential Manager")
	}
	c := &CredentialManager{}
	key := "test_roundtrip"
	t.Cleanup(func() { c.Delete(key) })
	if err := c.Write(key, "pä ss 日本語", "ChemAssistent test"); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Read(key); err != nil || v != "pä ss 日本語" {
		t.Fatalf("%q %v", v, err)
	}
	if all, err := c.ReadAll([]string{key, "test_missing"}); err != nil || len(all) != 1 || all[key] != "pä ss 日本語" {
		t.Fatalf("%v %v", all, err)
	}
	if err := c.Delete(key); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Read(key); err != nil || v != "" {
		t.Fatalf("%q %v", v, err)
	}
}
