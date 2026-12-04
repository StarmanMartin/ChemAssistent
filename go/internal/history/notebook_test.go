package history

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

func TestSaveWithKeepsCardsAndNotes(t *testing.T) {
	stateDir(t)
	id := NewID()
	messages := []map[string]any{{"role": "user", "content": "hi"}, {"role": "assistant", "content": "yo"}}
	cards := []notebook.Card{{Number: 1, Purpose: "p", Target: "chemotion", State: notebook.StateDone, Code: "x = 1", Stdout: "out\n"}}
	notes := []notebook.Note{{After: 1, Text: "Model: m"}}
	data, err := SaveWith(id, "T", "m", messages, nil, "api", "", Extras{Cards: cards, Notes: notes})
	if err != nil || len(data) == 0 {
		t.Fatalf("%v", err)
	}
	disk, _ := os.ReadFile(path(id))
	if !bytes.Equal(disk, data) {
		t.Error("the returned bytes are not the file")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path(id)); info.Mode().Perm() != 0o600 {
			t.Errorf("mode %o", info.Mode().Perm())
		}
	}
	got := Load(id)
	if got == nil || len(got.Cards) != 1 || got.Cards[0].Code != "x = 1" || got.Cards[0].Stdout != "out\n" || len(got.Notes) != 1 || got.Notes[0].After != 1 {
		t.Fatalf("%+v", got)
	}
	// Saving again keeps the created time.
	created := got.Created
	time.Sleep(10 * time.Millisecond)
	if _, err := SaveWith(id, "T2", "m", messages, nil, "api", "", Extras{}); err != nil {
		t.Fatal(err)
	}
	if again := Load(id); again.Created != created || again.Title != "T2" {
		t.Errorf("%+v", again)
	}
}

func writeLegacy(t *testing.T, id string, mod time.Time, extra string) string {
	t.Helper()
	_ = os.MkdirAll(paths.HistoryDir(), 0o700)
	file := filepath.Join(paths.HistoryDir(), id+".json")
	text := `{"title": "Legacy ` + id + `", "model": "m", "created": 1700000000.5, "updated": 1700000100.25,
 "messages": [{"role": "user", "content": "go"},
  {"role": "assistant", "content": null, "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "execute_python", "arguments": "{\"purpose\": \"P\", \"code\": \"print(1)\"}"}}]},
  {"role": "tool", "tool_call_id": "c1", "content": "The code ran successfully.\nPrinted output:\n1"},
  {"role": "assistant", "content": "done"}], "roots": ["/tmp/x"], "agent": "claude", "session": "s1"` + extra + `}`
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(file, mod, mod)
	return file
}

func TestMigrationConvertsOnceAndKeepsTheJSON(t *testing.T) {
	stateDir(t)
	older := time.Now().Add(-48 * time.Hour)
	newer := time.Now().Add(-1 * time.Hour)
	oldFile := writeLegacy(t, "20260101-000000-aaaaaa", older, "")
	newFile := writeLegacy(t, "20260102-000000-bbbbbb", newer, "")
	before, _ := os.ReadFile(oldFile)

	entries := Entries(0)
	if len(entries) != 2 || entries[0].ID != "20260102-000000-bbbbbb" || entries[1].ID != "20260101-000000-aaaaaa" {
		t.Fatalf("%+v", entries)
	}
	if entries[1].Title != "Legacy 20260101-000000-aaaaaa" || entries[1].Updated != 1700000100.25 || entries[1].Model != "m" {
		t.Errorf("%+v", entries[1])
	}
	if after, _ := os.ReadFile(oldFile); !bytes.Equal(before, after) {
		t.Error("the JSON file was changed")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Error("the JSON file is gone")
	}
	if _, err := os.Stat(filepath.Join(paths.HistoryDir(), markerName)); err != nil {
		t.Error("no marker")
	}
	got := Load("20260101-000000-aaaaaa")
	if got == nil || got.Agent != "claude" || got.Session != "s1" || got.Created != 1700000000.5 || len(got.Messages) != 4 ||
		len(got.Roots) != 1 {
		t.Fatalf("%+v", got)
	}
	if len(got.Cards) != 1 || got.Cards[0].Code != "print(1)" || got.Cards[0].Stdout == "" || got.Cards[0].State != notebook.StateDone {
		t.Errorf("cards = %+v", got.Cards)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path("20260101-000000-aaaaaa")); info.Mode().Perm() != 0o600 {
			t.Errorf("mode %o", info.Mode().Perm())
		}
	}

	// Idempotent: a changed notebook is not converted again, and a JSON that appears later stays alone.
	if _, err := SaveWith("20260101-000000-aaaaaa", "Changed", "m", []map[string]any{{"role": "user", "content": "x"}}, nil, "api", "", Extras{}); err != nil {
		t.Fatal(err)
	}
	writeLegacy(t, "20260103-000000-cccccc", time.Now(), "")
	if Count() != 2 || Load("20260101-000000-aaaaaa").Title != "Changed" || Load("20260103-000000-cccccc") != nil {
		t.Errorf("count %d", Count())
	}
}

// SavedIDs (self-test --check-data) lists old and new files without converting or writing anything.
func TestSavedIDsWritesNothing(t *testing.T) {
	stateDir(t)
	writeLegacy(t, "20260101-000000-aaaaaa", time.Now().Add(-2*time.Hour), "")
	writeLegacy(t, "20260102-000000-bbbbbb", time.Now().Add(-1*time.Hour), "")
	list := func() []string {
		names, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*"))
		return names
	}
	before := list()
	ids := SavedIDs()
	if len(ids) != 2 || ids[0] != "20260102-000000-bbbbbb" || ids[1] != "20260101-000000-aaaaaa" {
		t.Fatalf("%v", ids)
	}
	if after := list(); len(after) != len(before) {
		t.Fatalf("files changed: %v -> %v", before, after)
	}
	// After the conversion a notebook and its JSON backup count once.
	Entries(0)
	if ids := SavedIDs(); len(ids) != 2 {
		t.Fatalf("%v", ids)
	}
}

func TestMigrationSkipsBrokenFilesAndNeedsNoDirectory(t *testing.T) {
	stateDir(t)
	if Count() != 0 || len(Entries(0)) != 0 { // no history folder at all
		t.Fatal("entries without a folder")
	}
	_ = os.MkdirAll(paths.HistoryDir(), 0o700)
	_ = os.WriteFile(filepath.Join(paths.HistoryDir(), "broken.json"), []byte("{"), 0o600)
	writeLegacy(t, "good", time.Now(), "")
	if Count() != 1 || Load("broken") != nil || Load("good") == nil {
		t.Errorf("count %d", Count())
	}
}

func TestDeleteAndClearTakeTheOldJSONAlong(t *testing.T) {
	stateDir(t)
	a := writeLegacy(t, "a", time.Now(), "")
	b := writeLegacy(t, "b", time.Now(), "")
	if Count() != 2 {
		t.Fatal(Count())
	}
	Delete("a")
	if _, err := os.Stat(a); err == nil {
		t.Error("a.json stayed")
	}
	if n := Clear(); n != 1 {
		t.Errorf("cleared %d", n)
	}
	if _, err := os.Stat(b); err == nil {
		t.Error("b.json stayed")
	}
}

func TestLoadedNotebookIsAValidNbformat(t *testing.T) {
	stateDir(t)
	id := NewID()
	mustSave(t, id, "x", "m", nil, nil)
	raw, _ := os.ReadFile(path(id))
	var n struct {
		NBFormat int `json:"nbformat"`
		Cells    []any
	}
	if json.Unmarshal(raw, &n) != nil || n.NBFormat != 4 || n.Cells == nil {
		t.Errorf("%s", raw)
	}
}

func TestSaveWithKeepsUsage(t *testing.T) {
	stateDir(t)
	id := NewID()
	messages := []map[string]any{{"role": "user", "content": "hi"}, {"role": "assistant", "content": "yo"}}
	usage := map[string]any{"input_tokens": float64(10), "output_tokens": float64(2)}
	if _, err := SaveWith(id, "T", "m", messages, nil, "api", "", Extras{Usage: usage}); err != nil {
		t.Fatal(err)
	}
	got := Load(id)
	if got == nil || got.Usage["input_tokens"] != float64(10) || got.Usage["output_tokens"] != float64(2) {
		t.Fatalf("%+v", got)
	}
	if _, err := SaveWith(id, "T", "m", messages, nil, "api", "", Extras{}); err != nil {
		t.Fatal(err)
	}
	if got = Load(id); got.Usage != nil {
		t.Errorf("%+v", got.Usage)
	}
}

func TestSaveWithKeepsSubagents(t *testing.T) {
	stateDir(t)
	id := NewID()
	messages := []map[string]any{{"role": "user", "content": "hi"}, {"role": "assistant", "content": "yo"}}
	extras := Extras{
		Cards:     []notebook.Card{{Subagent: "call_d", Number: 1, Target: "chemotion", State: notebook.StateDone, Code: "1"}},
		Subagents: []notebook.SubagentRecord{{ID: "call_d", Index: 1, Task: "t", State: notebook.SubagentDone, Answer: "a"}},
	}
	if _, err := SaveWith(id, "T", "m", messages, nil, "api", "", extras); err != nil {
		t.Fatal(err)
	}
	got := Load(id)
	if got == nil || len(got.Subagents) != 1 || got.Subagents[0].Answer != "a" || len(got.Cards) != 1 || got.Cards[0].Subagent != "call_d" {
		t.Fatalf("%+v", got)
	}
}

// G15: the setup values are stored; a save without them keeps those of the file.
func TestSaveWithKeepsSetup(t *testing.T) {
	stateDir(t)
	id := NewID()
	messages := []map[string]any{{"role": "user", "content": "hi"}, {"role": "assistant", "content": "yo"}}
	setup := &notebook.Setup{ELNURL: "http://eln", VerifyTLS: true, ReleaseDir: "~/r/v402.0.1"}
	if _, err := SaveWith(id, "T", "m", messages, nil, "api", "", Extras{Setup: setup}); err != nil {
		t.Fatal(err)
	}
	data, err := SaveWith(id, "T", "m", messages, nil, "api", "", Extras{})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := notebook.Parse(data)
	if err != nil || doc.Setup == nil || *doc.Setup != *setup {
		t.Fatalf("setup %+v (%v)", doc.Setup, err)
	}
}
