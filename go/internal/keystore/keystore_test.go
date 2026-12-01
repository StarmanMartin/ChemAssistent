package keystore

import (
	"strings"
	"testing"
	"time"
)

// Tests here use SetOpener/UseBackend; the default (platform) opener refuses
// to open a real keyring in a test binary.

func TestTestsNeverProbeTheRealKeyring(t *testing.T) {
	t.Setenv(PrivateBusEnv, "")
	t.Cleanup(SetOpener(openPlatform)) // the real opener, with its guard
	if Available() {
		t.Fatal("a test binary must not reach a real keyring")
	}
	if p := Problem(); !strings.Contains(p, "tests never use the real keyring") {
		t.Fatalf("problem %q", p)
	}
	if _, err := Read("password"); err == nil || !strings.Contains(err.Error(), "no system keyring") {
		t.Fatalf("Read without keyring: %v", err)
	}
}

func TestAFailedKeyringProbeIsTriedAgain(t *testing.T) {
	attempts := 0
	t.Cleanup(SetOpener(func() (Backend, error) {
		attempts++
		if attempts == 1 {
			return nil, Errorf("the keyring daemon is not up yet")
		}
		return memBackend{}, nil
	}))
	oldRetry := ProbeRetry
	t.Cleanup(func() { ProbeRetry = oldRetry })
	if Available() || !strings.Contains(Problem(), "not up yet") {
		t.Fatalf("first probe should fail: %q", Problem())
	}
	if Available() || attempts != 1 { // not before ProbeRetry
		t.Fatalf("attempts %d", attempts)
	}
	ProbeRetry = 0
	if !Available() || attempts != 2 {
		t.Fatalf("second probe: attempts %d", attempts)
	}
	if Problem() != "" {
		t.Fatal(Problem())
	}
}

func TestUseNoneIsNeverProbedAgain(t *testing.T) {
	probes := 0
	t.Cleanup(SetOpener(func() (Backend, error) { probes++; return memBackend{}, nil }))
	restore := UseNone("no Secret Service")
	defer restore()
	oldRetry := ProbeRetry
	ProbeRetry = 0
	defer func() { ProbeRetry = oldRetry }()
	time.Sleep(time.Millisecond)
	if Available() || Problem() != "no Secret Service" || probes != 0 {
		t.Fatalf("available %v problem %q probes %d", Available(), Problem(), probes)
	}
}

func TestWriteWithAnEmptyValueDeletes(t *testing.T) {
	m := &recording{}
	t.Cleanup(UseBackend(m))
	if err := Write("k", "v", "label"); err != nil {
		t.Fatal(err)
	}
	if err := Write("k", "", "label"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.calls, ",") != "write:k,delete:k" {
		t.Fatal(m.calls)
	}
}

func TestUTF16RoundTrip(t *testing.T) {
	for _, s := range []string{"", "pw", "pä ssß 日本語", "emoji 😀 ✓"} {
		if got := fromUTF16le(utf16le(s)); got != s {
			t.Fatalf("%q -> %q", s, got)
		}
	}
	// "ab" is 61 00 62 00 in the Credential Manager's blob.
	if b := utf16le("ab"); len(b) != 4 || b[0] != 'a' || b[1] != 0 || b[2] != 'b' {
		t.Fatalf("% x", b)
	}
}

type memBackend struct{}

func (memBackend) Name() string                                { return "mem" }
func (memBackend) Read(string) (string, error)                 { return "", nil }
func (memBackend) ReadAll([]string) (map[string]string, error) { return nil, nil }
func (memBackend) Write(string, string, string) error          { return nil }
func (memBackend) Delete(string) error                         { return nil }

type recording struct {
	memBackend
	calls []string
}

func (r *recording) Write(k, v, l string) error { r.calls = append(r.calls, "write:"+k); return nil }
func (r *recording) Delete(k string) error      { r.calls = append(r.calls, "delete:"+k); return nil }
