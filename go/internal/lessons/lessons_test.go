package lessons

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// setup redirects the state dir (the lessons_file fixture) and fixes the date.
func setup(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	oldToday, oldMax := Today, MaxLessonsChars
	Today = func() string { return "2026-12-01" }
	t.Cleanup(func() { Today, MaxLessonsChars = oldToday, oldMax })
	return root
}

func save(t *testing.T, key, topic, text string) string {
	t.Helper()
	answer, err := SaveLesson("", key, topic, text)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func keys() []string {
	_, entries := Parse(ReadText())
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Key)
	}
	return out
}

func fileText(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(paths.LessonsFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSaveReplaceAndRemove(t *testing.T) {
	setup(t)
	if a := save(t, "sample-save-order", "chemotion_api", "Call save() before attach()."); !strings.Contains(a, "saved") {
		t.Error(a)
	}
	if a := save(t, "rdkit-import", "package", "Import Chem from rdkit."); !strings.Contains(a, "saved") {
		t.Error(a)
	}
	if !reflect.DeepEqual(keys(), []string{"sample-save-order", "rdkit-import"}) {
		t.Fatal(keys())
	}
	text := fileText(t)
	if !strings.HasPrefix(text, "## sample-save-order\n*") || !strings.Contains(text, "· chemotion_api") {
		t.Errorf("format: %q", text)
	}

	// The same key replaces the entry (and moves it to the end: it is fresh).
	if a := save(t, "sample-save-order", "chemotion_api", "Better: save() first."); !strings.Contains(a, "replaced") {
		t.Error(a)
	}
	if !reflect.DeepEqual(keys(), []string{"rdkit-import", "sample-save-order"}) {
		t.Fatal(keys())
	}
	text = fileText(t)
	if !strings.Contains(text, "Better: save() first.") || strings.Contains(text, "Call save() before") {
		t.Error(text)
	}

	if a, _ := RemoveLesson("rdkit-import"); a != "Lesson rdkit-import removed." {
		t.Error(a)
	}
	if a, _ := RemoveLesson("rdkit-import"); !strings.HasPrefix(a, "There is no lesson") {
		t.Error(a)
	}
	if !reflect.DeepEqual(keys(), []string{"sample-save-order"}) {
		t.Error(keys())
	}
	if info, _ := os.Stat(paths.LessonsFile()); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
}

func TestInvalidLessonsAreRefused(t *testing.T) {
	setup(t)
	for _, c := range [][3]string{
		{"Not A Slug!", "package", "x"},
		{"ok-key", "weather", "x"},
		{"ok-key", "package", " "},
		{"ok-key", "package", strings.Repeat("x", MaxLessonChars+1)},
		{"ok-key", "package", "a\n## injected"},
	} {
		if a := save(t, c[0], c[1], c[2]); !strings.HasPrefix(a, "Not saved") {
			t.Errorf("%q accepted: %s", c[0], a)
		}
	}
	if _, err := os.Stat(paths.LessonsFile()); err == nil {
		t.Error("the file exists")
	}
}

func TestTheOldestLessonsGoWhenTheFileIsFull(t *testing.T) {
	setup(t)
	MaxLessonsChars = 400
	var answer string
	for n := 0; n < 5; n++ {
		answer = save(t, fmt.Sprintf("lesson-%d", n), "other", fmt.Sprintf("Lesson number %d: ", n)+strings.Repeat("x", 60))
	}
	if !strings.Contains(answer, "dropped the oldest") {
		t.Error(answer)
	}
	kept := keys()
	if kept[len(kept)-1] != "lesson-4" || contains(kept, "lesson-0") {
		t.Error(kept)
	}
	if chars(fileText(t)) > 400 {
		t.Error("file too long")
	}
}

func TestHandEditsSurvive(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(paths.LessonsFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.LessonsFile(), []byte("My own notes {with braces}\n\n## kept\nfree text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	save(t, "new-one", "app", "Something.")
	text := fileText(t)
	if !strings.HasPrefix(text, "My own notes {with braces}") || !strings.Contains(text, "## kept\nfree text") || !strings.Contains(text, "## new-one") {
		t.Error(text)
	}
}

// The prompt part of test_lessons_reach_the_system_prompt: the lessons file's
// text goes in as it is (no formatting of braces). The system prompt itself is
// a later milestone's.
func TestLessonsReachTheSystemPrompt(t *testing.T) {
	setup(t)
	if PromptSection() != "" {
		t.Error("not empty")
	}
	save(t, "braces-ok", "package", "Use {'a': 1} and {0}.")
	if got := PromptSection(); !strings.Contains(got, "Use {'a': 1} and {0}.") {
		t.Error(got)
	}
}

func TestPromptSectionKeepsTheEndOfAHugeFile(t *testing.T) {
	setup(t)
	MaxLessonsChars = 50
	if err := WriteText(strings.Repeat("ä", 100) + "END"); err != nil {
		t.Fatal(err)
	}
	got := PromptSection()
	if chars(got) != 50 || !strings.HasSuffix(got, "END") {
		t.Errorf("%q", got)
	}
}

func TestAPICommit(t *testing.T) {
	ws := t.TempDir()
	git := filepath.Join(ws, "chemotionapi", ".git")
	sha := "0123456789abcdef0123456789abcdef01234567"
	write := func(name, text string) {
		file := filepath.Join(git, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(file), 0o755)
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if APICommit(ws) != "" {
		t.Error("no .git")
	}
	write("HEAD", sha+"\n") // detached
	if APICommit(ws) != "0123456" {
		t.Error("detached")
	}
	write("HEAD", "ref: refs/heads/main\n")
	if APICommit(ws) != "" {
		t.Error("ref without anything")
	}
	write("packed-refs", "# pack-refs\n"+sha+" refs/heads/main\nffffffffffffffffffffffffffffffffffffffff refs/tags/v1\n")
	if APICommit(ws) != "0123456" {
		t.Error("packed")
	}
	write("refs/heads/main", "abcdef0123456789abcdef0123456789abcdef01\n") // a loose ref wins
	if APICommit(ws) != "abcdef0" {
		t.Error("loose")
	}
	write("refs/heads/main", "not a sha\n")
	if APICommit(ws) != "" {
		t.Error("garbage")
	}
	if APICommit("") != "" {
		t.Error("no workspace")
	}
}

func TestTheEntryNamesTheAPICommit(t *testing.T) {
	setup(t)
	ws := t.TempDir()
	git := filepath.Join(ws, "chemotionapi", ".git")
	_ = os.MkdirAll(git, 0o755)
	_ = os.WriteFile(filepath.Join(git, "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644)
	if _, err := SaveLesson(ws, "with-commit", "chemotion_api", "x"); err != nil {
		t.Fatal(err)
	}
	if want := "*2026-12-01 · chemotion_api · chemotionapi 0123456*"; !strings.Contains(fileText(t), want) {
		t.Error(fileText(t))
	}
}

func TestParseRenderRoundTrip(t *testing.T) {
	head, entries := Parse("notes\n\n## a\n*x*\n\ntext\n\n## b\nmore\n")
	if head != "notes" || len(entries) != 2 || entries[0].Key != "a" || entries[1].Block != "## b\nmore" {
		t.Fatalf("%q %+v", head, entries)
	}
	if got := Render(head, entries); got != "notes\n\n## a\n*x*\n\ntext\n\n## b\nmore" {
		t.Error(got)
	}
	if head, entries = Parse("## only\nx"); head != "" || len(entries) != 1 {
		t.Error(head, entries)
	}
	if head, entries = Parse(""); head != "" || len(entries) != 0 {
		t.Error(head, entries)
	}
}
