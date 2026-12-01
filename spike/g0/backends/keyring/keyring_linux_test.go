//go:build linux

package keyring

import (
	"os"
	"strings"
	"testing"
	"time"
)

// These tests write into a keyring, so they run only inside run-private.sh's
// private session bus (never the user's own).
func openPrivate(t *testing.T) *SecretService {
	t.Helper()
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if os.Getenv("CHEMASSISTENT_PRIVATE_BUS") != "1" || !strings.Contains(addr, "/tmp/dbus-") ||
		strings.Contains(addr, "/run/user/") {
		t.Skip("refusing to touch a keyring outside run-private.sh (CHEMASSISTENT_PRIVATE_BUS=1, private bus)")
	}
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRoundTrip(t *testing.T) {
	s := openPrivate(t)
	keys := []string{"password", "ai_token", "unicode"}
	for _, k := range keys {
		t.Cleanup(func() { s.Delete(k) })
	}
	if err := s.Write("password", "s3cret", "ChemAssistent password"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("ai_token", "tok-1", "ChemAssistent ai_token"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("unicode", "pä ssß 日本語\n2nd line", "u"); err != nil {
		t.Fatal(err)
	}
	// replace
	if err := s.Write("ai_token", "tok-2", "ChemAssistent ai_token"); err != nil {
		t.Fatal(err)
	}
	all, err := s.ReadAll(keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all["password"] != "s3cret" || all["ai_token"] != "tok-2" || all["unicode"] != "pä ssß 日本語\n2nd line" {
		t.Fatalf("%q", all)
	}
	// only the asked keys
	if only, _ := s.ReadAll([]string{"password"}); len(only) != 1 {
		t.Fatalf("%q", only)
	}
	if v, err := s.Read("password"); err != nil || v != "s3cret" {
		t.Fatal(v, err)
	}
	if v, err := s.Read("missing"); err != nil || v != "" {
		t.Fatal(v, err)
	}
	if err := s.Delete("ai_token"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("ai_token"); err != nil { // deleting nothing is fine
		t.Fatal(err)
	}
	all, _ = s.ReadAll(keys)
	if _, ok := all["ai_token"]; ok || len(all) != 2 {
		t.Fatalf("%q", all)
	}
	// Items are in the default keyring.
	if !strings.HasPrefix(s.DefaultPath, "/org/freedesktop/secrets/collection/") {
		t.Fatal(s.DefaultPath)
	}
}

func TestTimeoutMessage(t *testing.T) {
	s := openPrivate(t)
	old := Timeout
	Timeout = time.Nanosecond
	defer func() { Timeout = old }()
	_, err := s.ReadAll([]string{"password"})
	if err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Fatalf("want a timeout error, got %v", err)
	}
}

// Last: it locks the private keyring, and without a display there is no prompt
// to unlock it again.
func TestZLocked(t *testing.T) {
	s := openPrivate(t)
	if err := s.Write("locked_probe", "x", "probe"); err != nil {
		t.Fatal(err)
	}
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	_, err := s.ReadAll([]string{"locked_probe"})
	if err == nil {
		t.Fatal("a locked keyring must not read as 'no secrets'")
	}
	t.Logf("ReadAll on a locked keyring: %v", err)
	if !strings.Contains(err.Error(), "still locked") {
		t.Fatalf("want the 'still locked' error, got %v", err)
	}
	if err := s.Write("locked_probe", "y", "probe"); err == nil {
		t.Fatal("writing into a locked keyring must fail without an unlock prompt")
	} else {
		t.Logf("Write on a locked keyring: %v", err)
	}
}
