package history

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// stateDir redirects every folder of the app into a throwaway directory
// (the state_dir fixture); the real ones are never touched.
func stateDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	old := MaxConversations
	t.Cleanup(func() { MaxConversations = old })
	return paths.StateDir()
}

func userMessages(text string) []map[string]any {
	return []map[string]any{{"role": "user", "content": text}}
}

func mustSave(t *testing.T, id, title, model string, messages any, roots []string) {
	t.Helper()
	if err := Save(id, title, model, messages, roots, "api", ""); err != nil {
		t.Fatal(err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	stateDir(t)
	id := NewID()
	mustSave(t, id, "Hello   world!", "test-model", userMessages("Hi"), []string{"/tmp/attached.csv"})

	data := Load(id)
	if data == nil {
		t.Fatal("not loaded")
	}
	if data.Title != "Hello world!" { // whitespace collapsed
		t.Errorf("title %q", data.Title)
	}
	if data.Model != "test-model" || !reflect.DeepEqual(data.Roots, []string{"/tmp/attached.csv"}) {
		t.Errorf("%+v", data)
	}
	if len(data.Messages) != 1 || compact(data.Messages[0]) != `{"content":"Hi","role":"user"}` {
		t.Errorf("messages %s", data.Messages)
	}
	if data.Created == 0 || data.Updated == 0 || data.Agent != "api" {
		t.Errorf("%+v", data)
	}
}

func TestSaveKeepsTheCreatedTime(t *testing.T) {
	stateDir(t)
	id := NewID()
	mustSave(t, id, "First", "m", nil, nil)
	created := Load(id).Created
	time.Sleep(5 * time.Millisecond)
	mustSave(t, id, "Second", "m", nil, nil)
	if got := Load(id); got.Created != created || got.Title != "Second" {
		t.Errorf("created %v != %v", got.Created, created)
	}
}

// setAge gives a saved file a modification time (the tests would otherwise
// depend on the file system's clock resolution).
func setAge(t *testing.T, id string, secondsAgo int) {
	t.Helper()
	when := time.Now().Add(-time.Duration(secondsAgo) * time.Second)
	if err := os.Chtimes(path(id), when, when); err != nil {
		t.Fatal(err)
	}
}

func TestEntriesAreNewestFirst(t *testing.T) {
	stateDir(t)
	first, second := NewID(), NewID()
	mustSave(t, first, "Old one", "m1", nil, nil)
	mustSave(t, second, "New one", "m2", nil, nil)
	setAge(t, first, 100)
	setAge(t, second, 10)

	got := Entries(0)
	if len(got) != 2 || got[0].ID != second || got[1].ID != first {
		t.Fatalf("%+v", got)
	}
	if got[0].Title != "New one" || got[1].Title != "Old one" || got[0].Model != "m2" || got[0].Updated == 0 {
		t.Errorf("%+v", got)
	}
	if limited := Entries(1); len(limited) != 1 || limited[0] != got[0] {
		t.Errorf("limit: %+v", limited)
	}
}

func TestBrokenFilesAreSkipped(t *testing.T) {
	stateDir(t)
	if err := os.MkdirAll(paths.HistoryDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.HistoryDir(), "broken.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustSave(t, NewID(), "Good", "m", nil, nil)

	if got := Entries(0); len(got) != 1 {
		t.Errorf("%+v", got)
	}
	if Load("broken.json") != nil || Load("broken") != nil {
		t.Error("a broken file loaded")
	}
}

func TestLoadNeedsAMessageList(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(paths.HistoryDir(), 0o700)
	files := map[string]string{"a": `[]`, "b": `{"title": "x"}`, "c": `{"messages": null}`, "d": `{"messages": {}}`, "ok": `{"messages": []}`}
	for name, text := range files { // old JSON files are converted on first use
		_ = os.WriteFile(filepath.Join(paths.HistoryDir(), name+".json"), []byte(text), 0o600)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if Load(name) != nil {
			t.Errorf("%s loaded", name)
		}
	}
	if got := Load("ok"); got == nil || got.Agent != "api" {
		t.Errorf("%+v", got)
	}
}

func TestDeleteRemovesTheExchangeFolder(t *testing.T) {
	stateDir(t)
	id := NewID()
	folder := ExchangeDir(id)
	_ = os.MkdirAll(folder, 0o700)
	_ = os.WriteFile(filepath.Join(folder, "figure.png"), []byte("png"), 0o600)
	mustSave(t, id, "With exchange", "m", nil, nil)

	Delete(id)

	if Load(id) != nil {
		t.Error("still there")
	}
	if _, err := os.Stat(folder); err == nil {
		t.Error("exchange folder left")
	}
}

func TestDeleteRemovesTheDownloadsFolder(t *testing.T) {
	// Files the Details panel downloaded for "Open" (M9) go with the conversation.
	state := stateDir(t)
	id := NewID()
	folder := DownloadsDir(id)
	_ = os.MkdirAll(folder, 0o700)
	_ = os.WriteFile(filepath.Join(folder, "x.jdx"), []byte("data"), 0o600)
	mustSave(t, id, "With a download", "m", nil, nil)

	Delete(id)

	if _, err := os.Stat(folder); err == nil {
		t.Error("downloads folder left")
	}
	if paths.DownloadsDir() != filepath.Join(state, "downloads") { // never the real STATE_DIR
		t.Error(paths.DownloadsDir())
	}
}

func TestClearCountsAndRemovesEverything(t *testing.T) {
	stateDir(t)
	for i := 0; i < 3; i++ {
		mustSave(t, NewID(), "A conversation", "m", nil, nil)
	}
	_ = os.MkdirAll(ExchangeDir("never-saved"), 0o700)
	_ = os.MkdirAll(DownloadsDir("never-saved"), 0o700)

	if got := Clear(); got != 3 {
		t.Errorf("cleared %d", got)
	}
	if len(Entries(0)) != 0 || Count() != 0 {
		t.Error("entries left")
	}
	for _, dir := range []string{paths.ExchangeDir(), paths.DownloadsDir()} {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s left", dir)
		}
	}
}

func TestIDsCannotLeaveTheDirectory(t *testing.T) {
	stateDir(t)
	if filepath.Base(path("../evil")) != "evil.ipynb" {
		t.Error(path("../evil"))
	}
	if filepath.Dir(path("a/b")) != paths.HistoryDir() {
		t.Error(path("a/b"))
	}
	if filepath.Dir(ExchangeDir("../x")) != paths.ExchangeDir() || filepath.Dir(DownloadsDir("../x")) != paths.DownloadsDir() {
		t.Error("exchange or downloads left their directory")
	}
}

func TestPruneKeepsTheNewest(t *testing.T) {
	stateDir(t)
	MaxConversations = 2
	var ids []string
	for i := 0; i < 4; i++ {
		id := NewID()
		ids = append(ids, id)
		mustSave(t, id, id, "m", nil, nil)
		setAge(t, id, 100-10*i) // later = newer; the next save prunes by these times
	}
	left := map[string]bool{}
	for _, e := range Entries(0) {
		left[e.ID] = true
	}
	if len(left) != 2 || !left[ids[2]] || !left[ids[3]] {
		t.Errorf("%v from %v", left, ids)
	}
}

func TestAgeWording(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)
	at := func(d time.Duration) float64 { return float64(now.Add(-d).Unix()) }
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{10 * time.Second, "just now"},
		{120 * time.Second, "2 min ago"},
		{2 * time.Hour, "13:30"},              // earlier today
		{18 * time.Hour, "yesterday"},         // 21:30 the day before
		{3 * 24 * time.Hour, "28 Nov"},        // this year
		{400 * 24 * time.Hour, "27 Oct 2025"}, // another year
	}
	for _, c := range cases {
		if got := AgeAt(at(c.ago), now); got != c.want {
			t.Errorf("%v ago: %q, want %q", c.ago, got, c.want)
		}
	}
	if Age(float64(time.Now().Unix())-10) != "just now" {
		t.Error("Age")
	}
}

func TestFilesArePrivate(t *testing.T) {
	stateDir(t)
	id := NewID()
	mustSave(t, id, "Secret", "m", nil, nil)
	info, err := os.Stat(path(id))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path(id))
	if !json.Valid(raw) || !strings.HasSuffix(string(raw), "}\n") || !strings.Contains(string(raw), "\n   \"title\": ") {
		t.Errorf("format: %s", raw)
	}
	if _, err := os.Stat(path(id) + ".tmp"); err == nil {
		t.Error(".tmp left")
	}
}

func TestDropUnsavedDownloads(t *testing.T) {
	stateDir(t)
	saved, unsaved := NewID(), NewID()
	mustSave(t, saved, "x", "m", nil, nil)
	for _, id := range []string{saved, unsaved} {
		_ = os.MkdirAll(DownloadsDir(id), 0o700)
	}
	DropUnsavedDownloads(saved)
	DropUnsavedDownloads(unsaved)
	if _, err := os.Stat(DownloadsDir(saved)); err != nil {
		t.Error("the saved conversation's downloads were removed")
	}
	if _, err := os.Stat(DownloadsDir(unsaved)); err == nil {
		t.Error("the unsaved conversation's downloads stayed")
	}
}

func compact(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return err.Error()
	}
	return buf.String()
}

func jsonUnmarshal(raw json.RawMessage, into any) error { return json.Unmarshal(raw, into) }
