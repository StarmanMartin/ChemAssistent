//go:build linux

package keystore

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestTheCopyInTheDefaultKeyringWins(t *testing.T) {
	// The search covers every keyring; Write updates only the default one.
	old := foundItem{key: "password", value: "old", modified: 2}
	def := foundItem{key: "password", value: "p", inDefault: true, modified: 1}
	for _, items := range [][]foundItem{{old, def}, {def, old}} {
		got, err := chooseSecrets(items)
		if err != nil || got["password"] != "p" || len(got) != 1 {
			t.Fatalf("%v %v", got, err)
		}
	}
	// Without a copy in the default keyring, the newest.
	older := foundItem{key: "password", value: "older", modified: 1}
	for _, items := range [][]foundItem{{older, old}, {old, older}} {
		got, err := chooseSecrets(items)
		if err != nil || got["password"] != "old" {
			t.Fatalf("%v %v", got, err)
		}
	}
}

func TestADismissedUnlockPromptIsAnError(t *testing.T) {
	if got, err := chooseSecrets([]foundItem{{key: "password", value: "p", inDefault: true}}); err != nil || got["password"] != "p" {
		t.Fatal(got, err)
	}
	if got, err := chooseSecrets(nil); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	// The user cancelled the prompt: the items stay locked, the service raises nothing.
	locked := []foundItem{{key: "password", locked: true}, {key: "ai_token", locked: true}}
	if _, err := chooseSecrets(locked); err == nil || !strings.Contains(err.Error(), "still locked") {
		t.Fatalf("want still locked, got %v", err)
	}
	// A locked copy in another keyring does not hide one that was read.
	got, err := chooseSecrets([]foundItem{{key: "password", value: "p", inDefault: true}, locked[0]})
	if err != nil || got["password"] != "p" {
		t.Fatal(got, err)
	}
}

// The tests below write into a real keyring, so they run only inside
// run-private.sh's private session bus (never the user's own).
func openPrivate(t *testing.T, forcePlain bool) *SecretService {
	t.Helper()
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if os.Getenv(PrivateBusEnv) != "1" || !strings.Contains(addr, "/tmp/dbus-") || strings.Contains(addr, "/run/user/") {
		t.Skip("refusing to touch a keyring outside run-private.sh (CHEMASSISTENT_PRIVATE_BUS=1, private bus)")
	}
	s, err := OpenSecretService(forcePlain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func roundTrip(t *testing.T, s *SecretService) {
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
	if err := s.Write("ai_token", "tok-2", "ChemAssistent ai_token"); err != nil { // replaces
		t.Fatal(err)
	}
	all, err := s.ReadAll(keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all["password"] != "s3cret" || all["ai_token"] != "tok-2" || all["unicode"] != "pä ssß 日本語\n2nd line" {
		t.Fatalf("%q", all)
	}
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
	if all, _ = s.ReadAll(keys); len(all) != 2 || all["ai_token"] != "" {
		t.Fatalf("%q", all)
	}
	if !strings.HasPrefix(s.DefaultPath, "/org/freedesktop/secrets/collection/") {
		t.Fatal(s.DefaultPath)
	}
}

func TestPrivateBusRoundTripEncrypted(t *testing.T) {
	s := openPrivate(t, false)
	if !s.Encrypted() {
		t.Fatal("the session should be encrypted (dh-ietf1024-sha256-aes128-cbc-pkcs7)")
	}
	roundTrip(t, s)
}

func TestPrivateBusRoundTripPlain(t *testing.T) {
	s := openPrivate(t, true)
	if s.Encrypted() {
		t.Fatal("forced plain")
	}
	roundTrip(t, s)
}

func TestPrivateBusEncryptedWritesAreReadByAPlainSession(t *testing.T) {
	enc := openPrivate(t, false)
	plain := openPrivate(t, true)
	t.Cleanup(func() { enc.Delete("crossed") })
	if err := enc.Write("crossed", "pä ss", "x"); err != nil {
		t.Fatal(err)
	}
	if v, err := plain.Read("crossed"); err != nil || v != "pä ss" {
		t.Fatalf("%q %v", v, err)
	}
	if err := plain.Write("crossed", "second", "x"); err != nil {
		t.Fatal(err)
	}
	if v, err := enc.Read("crossed"); err != nil || v != "second" {
		t.Fatalf("%q %v", v, err)
	}
}

func TestPrivateBusTimeoutMessage(t *testing.T) {
	s := openPrivate(t, false)
	old := Timeout
	Timeout = time.Nanosecond
	defer func() { Timeout = old }()
	_, err := s.ReadAll([]string{"password"})
	if err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Fatalf("want a timeout error, got %v", err)
	}
}

// Last (the name sorts after the others): it locks the private keyring, and
// without a display there is no prompt to unlock it again.
func TestZPrivateBusLocked(t *testing.T) {
	s := openPrivate(t, false)
	if err := s.Write("locked_probe", "x", "probe"); err != nil {
		t.Fatal(err)
	}
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	_, err := s.ReadAll([]string{"locked_probe"})
	if err == nil || !strings.Contains(err.Error(), "still locked") {
		t.Fatalf("a locked keyring must not read as 'no secrets': %v", err)
	}
	if err := s.Write("locked_probe", "y", "probe"); err == nil {
		t.Fatal("writing into a locked keyring must fail without an unlock prompt")
	}
}

// Steps of run-private.sh compat: Python's keystore.py (libsecret) and this
// package share one private keyring. The wrapper runs Go write, Python
// read+write, Go read, Python delete, Go read again.
func TestPrivateBusCompatGoWrite(t *testing.T) {
	if os.Getenv("CHEM_COMPAT") != "1" {
		t.Skip("run by run-private.sh compat")
	}
	s := openPrivate(t, false)
	for k, v := range map[string]string{"password": "from-go ä ✓", "gemini_token": "go-token"} {
		if err := s.Write(k, v, "ChemAssistent "+k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateBusCompatGoRead(t *testing.T) {
	if os.Getenv("CHEM_COMPAT") != "1" {
		t.Skip("run by run-private.sh compat")
	}
	s := openPrivate(t, false)
	got, err := s.ReadAll([]string{"password", "ai_token", "gemini_token"})
	if err != nil {
		t.Fatal(err)
	}
	switch os.Getenv("CHEM_COMPAT_STEP") {
	case "after-python-write": // python replaced password, added ai_token, kept gemini_token
		if got["password"] != "from-python ä" || got["ai_token"] != "py-token" || got["gemini_token"] != "go-token" || len(got) != 3 {
			t.Fatalf("%q", got)
		}
	case "after-python-delete": // python deleted ai_token
		if got["password"] != "from-python ä" || got["gemini_token"] != "go-token" || len(got) != 2 {
			t.Fatalf("%q", got)
		}
	default:
		t.Fatal("no CHEM_COMPAT_STEP")
	}
}
