//go:build windows

package keyring

import (
	"os"
	"testing"
)

// Touches the real Credential Manager: only on a throwaway CI runner.
func TestWindowsCredentialManagerRoundTrip(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_WINDOWS_CI") != "1" {
		t.Skip("set CHEMASSISTENT_WINDOWS_CI=1 (writes ChemAssistent/spike-test-* credentials)")
	}
	s, err := OpenStore()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const key = "spike-test-ä€-key"
	defer s.Delete(key)
	if v, err := s.Read(key); err != nil || v != "" {
		t.Fatalf("fresh key: %q %v", v, err)
	}
	secret := "pässwörd €é 日本語 \U0001F600"
	if err := s.Write(key, secret, "ChemAssistent spike test"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Read(key); err != nil || v != secret {
		t.Fatalf("read back %q %v", v, err)
	}
	all, err := s.ReadAll([]string{key, "spike-test-missing"})
	if err != nil || all[key] != secret || len(all) != 1 {
		t.Fatalf("ReadAll %v %v", all, err)
	}
	if err := s.Delete(key); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Read(key); v != "" {
		t.Fatalf("still there: %q", v)
	}
	if err := s.Delete(key); err != nil {
		t.Fatalf("deleting a missing key must not fail: %v", err)
	}
}
