package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Compatibility with the Python app (owner decision D6): go/testdata/compat/config/
// holds what config.py wrote (make_config.py generate); the Go tests read it.
// What this package writes is verified by the same script (make_config.py
// --check DIR) after TestCompatWriteForPython wrote it into
// CHEMASSISTENT_COMPAT_OUT.

const compatDir = "../../testdata/compat/config"

// pyView is the Config under config.py's field names (the common fields).
func pyView(c Config) map[string]any {
	servers := []any{}
	for _, s := range c.MCPServers {
		args := []any{}
		for _, a := range s.Args {
			args = append(args, a)
		}
		servers = append(servers, map[string]any{"name": s.Name, "command": s.Command, "args": args, "env": s.Env,
			"url": s.URL, "headers": s.Headers, "enabled": s.Enabled})
	}
	var types any
	if c.ExplorerTypes != nil {
		types = c.ExplorerTypes
	}
	return map[string]any{
		"url": c.URL, "user": c.User, "password": c.Password, "verify_tls": c.VerifyTLS,
		"ai_url": c.AIURL, "ai_token": c.AIToken, "ai_model": c.AIModel,
		"execution_timeout": c.ExecutionTimeout, "prompt_width": c.PromptWidth, "hotkey": c.Hotkey, "auto_run": c.AutoRun,
		"jupyter_url": c.JupyterURL, "jupyter_token": c.JupyterToken, "jupyter_password": c.JupyterPassword,
		"jupyter_folder": c.JupyterFolder, "jupyter_verify_tls": c.JupyterVerifyTLS,
		"agent": c.Agent, "agent_command": c.AgentCommand, "developer_mode": c.DeveloperMode,
		"github_token": c.GithubToken, "history_access": c.HistoryAccess, "training_data": c.TrainingData,
		"mcp_servers": servers, "explorer_types": types,
	}
}

// normalize does a JSON round trip (the same Go types on both sides).
func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	var out any
	must(t, json.Unmarshal(b, &out))
	return out
}

// snapshot is what make_config.py's snapshot() records.
func snapshot(t *testing.T) map[string]any {
	t.Helper()
	r := raw()
	enc, err := Encode(r.Map, false)
	must(t, err)
	var rawMap any
	must(t, json.Unmarshal(enc, &rawMap))
	out := map[string]any{"raw": rawMap}
	c, err := LoadConfig(Options{})
	if err != nil {
		out["error"] = strings.ReplaceAll(err.Error(), paths.ConfigFile(), "<CONFIG_FILE>")
	} else {
		out["load"] = normalize(t, pyView(c))
	}
	return out
}

func installCase(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	must(t, err)
	must(t, os.MkdirAll(paths.ConfigDir(), 0o755))
	must(t, os.WriteFile(paths.ConfigFile(), data, 0o600))
	if kr, err := os.ReadFile(filepath.Join(dir, "keyring.json")); err == nil {
		fake := setupFake(t)
		var secrets map[string]string
		must(t, json.Unmarshal(kr, &secrets))
		for k, v := range secrets {
			fake.Set(k, v)
		}
	} else {
		nokeyring(t)
	}
}

func TestCompatPythonFiles(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join(compatDir, "*"))
	must(t, err)
	if len(dirs) < 10 {
		t.Fatalf("only %d fixture cases in %s", len(dirs), compatDir)
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			setup(t)
			installCase(t, dir)
			var expected map[string]any
			b, err := os.ReadFile(filepath.Join(dir, "expected.json"))
			must(t, err)
			must(t, json.Unmarshal(b, &expected))

			got := snapshot(t)
			// raw: every key Python reads, with the same value (Go adds its own keys)
			want := expected["raw"].(map[string]any)
			have := got["raw"].(map[string]any)
			for key, value := range want {
				if !reflect.DeepEqual(have[key], value) {
					t.Errorf("raw[%q]: got %#v, want %#v", key, have[key], value)
				}
			}
			if wantErr, ok := expected["error"]; ok {
				if got["error"] != wantErr {
					t.Errorf("error: got %v, want %v", got["error"], wantErr)
				}
			} else {
				if got["error"] != nil {
					t.Fatalf("Go cannot load it: %v", got["error"])
				}
				if !reflect.DeepEqual(got["load"], expected["load"]) {
					gb, _ := json.MarshalIndent(got["load"], "", " ")
					wb, _ := json.MarshalIndent(expected["load"], "", " ")
					t.Errorf("load differs:\ngot  %s\nwant %s", gb, wb)
				}
			}

			// Re-encoding what Python wrote gives the same bytes (layout, ensure_ascii, number text).
			original, err := os.ReadFile(filepath.Join(dir, "config.json"))
			must(t, err)
			m, err := ParseMap(original)
			must(t, err)
			enc, err := Encode(m, true)
			must(t, err)
			if !bytes.Equal(append(enc, '\n'), original) {
				t.Errorf("re-encoding differs from Python's bytes:\n%s", enc)
			}
		})
	}
}

// A Go read-modify-write of a Python-written file keeps unknown keys and their order.
func TestCompatUnknownKeysSurviveASave(t *testing.T) {
	setup(t)
	installCase(t, filepath.Join(compatDir, "unknown_keys"))
	before, err := ParseMap(mustRead(t, paths.ConfigFile()))
	must(t, err)
	must(t, SaveSetting("explorer_types", []string{"x"}))
	saveCfg(t, raw().Map)
	after, err := ParseMap(mustRead(t, paths.ConfigFile()))
	must(t, err)
	idx := func(m *Map, key string) int {
		for i, k := range m.Keys() {
			if k == key {
				return i
			}
		}
		return -1
	}
	// The known keys come in Example()'s order (as in config.py: {**EXAMPLE, **file});
	// the relative order of the unknown keys that were there is the same.
	example := Example()
	last := -1
	for _, key := range before.Keys() {
		if key == SecretStoreKey || example.Has(key) {
			continue
		}
		i := idx(after, key)
		if i < 0 {
			t.Fatalf("%q was dropped", key)
		}
		if i < last {
			t.Fatalf("%q moved", key)
		}
		last = i
	}
	for _, key := range []string{"zzz_unknown", "aaa_unknown", "dock_layout", "big"} {
		b, _ := Encode(before.Value(key), true)
		a, _ := Encode(after.Value(key), true)
		if !bytes.Equal(a, b) {
			t.Fatalf("%q changed:\n%s\n%s", key, b, a)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}
