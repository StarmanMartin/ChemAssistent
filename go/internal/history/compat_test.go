package history

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

const compatID = "20260101-120000-abc123"

// copyFixtures puts the files Python's make_history.py wrote into the state dir.
func copyFixtures(t *testing.T) {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "compat", "history", "*.json"))
	if len(matches) == 0 {
		t.Fatal("no compat fixtures (go/testdata/compat/history)")
	}
	_ = os.MkdirAll(paths.HistoryDir(), 0o700)
	for _, file := range matches {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(paths.HistoryDir(), filepath.Base(file)), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCompatReadPythonFiles: what Python's history.save wrote is read to the same values.
func TestCompatReadPythonFiles(t *testing.T) {
	stateDir(t)
	copyFixtures(t)

	data := Load(compatID)
	if data == nil {
		t.Fatal("not loaded")
	}
	if data.Title != "Proben anzeigen – \U0001f9ea" || data.Model != "alias.complex-local" || data.Agent != "claude" || data.Session != "sess-1" {
		t.Errorf("%+v", data)
	}
	if !reflect.DeepEqual(data.Roots, []string{"/tmp/attached.csv", "/home/x/Paper ü.pdf"}) {
		t.Errorf("roots %v", data.Roots)
	}
	if data.Created <= 0 || data.Updated < data.Created {
		t.Errorf("times %v %v", data.Created, data.Updated)
	}
	var messages []map[string]any
	for _, raw := range data.Messages {
		var m map[string]any
		if err := jsonUnmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, m)
	}
	if len(messages) != 4 || messages[0]["content"] != "Zeig mir die Proben äöü – \U0001f9ea\nzweite Zeile" ||
		messages[1]["content"] != nil || messages[1]["reasoning_content"] != "denke" ||
		messages[3]["content"] != "Fertig: <b>&</b> \"quoted\" \\ backslash" {
		t.Errorf("%v", messages)
	}
	calls := messages[1]["tool_calls"].([]any)
	if function := calls[0].(map[string]any)["function"].(map[string]any); function["arguments"] != `{"code": "print(1)"}` {
		t.Errorf("%v", function)
	}

	// The older file without agent/session.
	old := Load("20240101-000000-000000")
	if old == nil || old.Agent != "api" || old.Session != "" || old.Created != 1700000000.5 || old.Updated != 1700000100.25 {
		t.Errorf("%+v", old)
	}
	entries := Entries(0)
	if len(entries) != 2 {
		t.Fatalf("%+v", entries)
	}
	for _, e := range entries {
		if e.ID == "20240101-000000-000000" && (e.Title != "Old one" || e.Updated != 1700000100.25 || e.Model != "m") {
			t.Errorf("%+v", e)
		}
	}
	// Go keeps going with a Python file: created stays.
	if err := Save(compatID, "Weiter", "m", data.Messages, data.Roots, data.Agent, data.Session); err != nil {
		t.Fatal(err)
	}
	if again := Load(compatID); again.Created != data.Created || again.Title != "Weiter" || len(again.Messages) != 4 {
		t.Errorf("%+v", again)
	}
}

// TestCompatWrite writes what Python's `make_history.py --check <dir>` verifies.
// It runs only with CHEMASSISTENT_COMPAT_OUT=<dir> (and never starts Python).
func TestCompatWrite(t *testing.T) {
	out := os.Getenv("CHEMASSISTENT_COMPAT_OUT")
	if out == "" {
		t.Skip("CHEMASSISTENT_COMPAT_OUT is not set")
	}
	state := filepath.Join(out, "state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("LOCALAPPDATA", state)
	for _, dir := range []string{paths.HistoryDir(), paths.ExchangeDir(), paths.DownloadsDir()} {
		_ = os.RemoveAll(dir)
	}
	messages := []map[string]any{
		{"role": "user", "content": "Zeig mir die Proben äöü – \U0001f9ea\nzweite Zeile"},
		{"role": "assistant", "content": nil, "reasoning_content": "denke",
			"tool_calls": []any{map[string]any{"id": "call_1", "type": "function",
				"function": map[string]any{"name": "execute_python", "arguments": "{\"code\": \"print(1)\"}"}}}},
		{"role": "tool", "tool_call_id": "call_1", "content": "ran\n1"},
		{"role": "assistant", "content": "Fertig: <b>&</b> \"quoted\" \\ backslash"},
	}
	roots := []string{"/tmp/attached.csv", "/home/x/Paper ü.pdf"}
	for _, dir := range []string{ExchangeDir(compatID), DownloadsDir(compatID)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o600)
	}
	if err := Save(compatID, "  Proben   anzeigen – \U0001f9ea ", "alias.complex-local", messages, roots, "claude", "sess-1"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Log("written to", out)
	}
}
