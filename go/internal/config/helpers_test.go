package config

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// setup redirects the config and state folders to throwaway directories (never
// the user's), clears the environment overrides, and puts an empty in-memory
// keyring behind keystore. The keyring package's default backend refuses to
// open in a test binary anyway.
func setup(t *testing.T) *keystoretest.Fake {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	for _, name := range []string{PasswordEnv, AITokenEnv, GeminiTokenEnv} {
		t.Setenv(name, "")
	}
	ResetForTest()
	oldTTL, oldRetry, oldWait := SecretTTL, SecretRetry, SaveLockWait
	t.Cleanup(func() {
		SecretTTL, SecretRetry, SaveLockWait = oldTTL, oldRetry, oldWait
		ResetForTest()
	})
	if strings.Contains(paths.ConfigDir(), "/.config/") && os.Getenv("XDG_CONFIG_HOME") == "" {
		t.Fatal("the config dir must be redirected")
	}
	return keystoretest.Install(t)
}

// settings is config.py's tests' SETTINGS.
func settings() *Map {
	return MapOf("url", "http://chemotion.test", "user", "u", "password", "p",
		"ai_url", "http://ai.test/v1", "ai_model", "m", "ai_token", "t",
		"jupyter_url", "http://j.test", "jupyter_token", "", "jupyter_password", "jp",
		"github_token", "gh")
}

func with(m *Map, kv ...any) *Map {
	out := m.Clone()
	for i := 0; i+1 < len(kv); i += 2 {
		out.Set(kv[i].(string), kv[i+1])
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func saveCfg(t *testing.T, m *Map) {
	t.Helper()
	must(t, SaveRawConfig(m))
}

// onDisk is config.json as plain Go values.
func onDisk(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(paths.ConfigFile())
	must(t, err)
	var out map[string]any
	must(t, json.Unmarshal(data, &out))
	return out
}

func writeConfig(t *testing.T, m *Map) {
	t.Helper()
	must(t, WritePrivateJSON(paths.ConfigFile(), m))
}

func load(t *testing.T) Config {
	t.Helper()
	c, err := LoadConfig(Options{})
	must(t, err)
	return c
}

func raw() *RawConfig { return ReadRawConfig(Options{}) }

// dropCache is monkeypatch.setattr(config, "_secrets_cache", None).
func dropCache() {
	secretsMu.Lock()
	cache = nil
	secretsMu.Unlock()
}

func cacheNil() bool {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	return cache == nil
}

func waitReader(t *testing.T) {
	t.Helper()
	secretsMu.Lock()
	r := reader
	secretsMu.Unlock()
	if r != nil {
		<-r.done
	}
}

func eq(t *testing.T, got, want any, what string) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Fatalf("%s: got %s, want %s", what, g, w)
	}
}

func contains(t *testing.T, s, part string) {
	t.Helper()
	if !strings.Contains(s, part) {
		t.Fatalf("%q does not contain %q", s, part)
	}
}

type counter struct {
	mu sync.Mutex
	n  int
}

func (c *counter) inc() { c.mu.Lock(); c.n++; c.mu.Unlock() }
func (c *counter) get() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

var _ keystore.Backend = (*keystoretest.Fake)(nil)

func nokeyring(t *testing.T) { keystoretest.NoKeyring(t) }

func jsonNumber(n int) json.Number { return json.Number(strconv.Itoa(n)) }

// setupFake is the keyring of setup() again (installCase runs after setup).
func setupFake(t *testing.T) *keystoretest.Fake { return keystoretest.Install(t) }
