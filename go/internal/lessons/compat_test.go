package lessons

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

const compatHead = "My own notes {with braces} ä"

// TestCompatReadPythonFile: the lessons.md Python's make_lessons.py wrote is read to the same values.
func TestCompatReadPythonFile(t *testing.T) {
	setup(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "compat", "lessons", "lessons.md"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(paths.LessonsFile()), 0o700)
	if err := os.WriteFile(paths.LessonsFile(), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	head, entries := Parse(ReadText())
	if head != compatHead || len(entries) != 2 || entries[0].Key != "rdkit-import" || entries[1].Key != "sample-save-order" {
		t.Fatalf("%q %+v", head, entries)
	}
	meta := regexp.MustCompile(`^## [a-z0-9-]+\n\*\d{4}-\d\d-\d\d \x{00b7} (chemotion_api|package)( \x{00b7} chemotionapi [0-9a-f]{7})?\*\n\n`)
	for _, entry := range entries {
		if !meta.MatchString(entry.Block) {
			t.Errorf("format: %q", entry.Block)
		}
	}
	if !strings.HasSuffix(entries[1].Block, "Better: save() first – ü.") {
		t.Errorf("%q", entries[1].Block)
	}
	if PromptSection() != strings.TrimSpace(string(raw)) {
		t.Error("the prompt section is not the file")
	}
	// Go keeps going with it: the head and the other entries stay.
	if a := save(t, "rdkit-import", "package", "Changed."); !strings.Contains(a, "replaced") {
		t.Error(a)
	}
	if h, _ := Parse(ReadText()); h != compatHead || !reflect.DeepEqual(keys(), []string{"sample-save-order", "rdkit-import"}) {
		t.Errorf("%q %v", h, keys())
	}
}

// TestCompatWrite writes what Python's `make_lessons.py --check <dir>` verifies.
// It runs only with CHEMASSISTENT_COMPAT_OUT=<dir> (and never starts Python).
func TestCompatWrite(t *testing.T) {
	out := os.Getenv("CHEMASSISTENT_COMPAT_OUT")
	if out == "" {
		t.Skip("CHEMASSISTENT_COMPAT_OUT is not set")
	}
	state := filepath.Join(out, "state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("LOCALAPPDATA", state)
	_ = os.Remove(paths.LessonsFile())
	if err := WriteText(compatHead); err != nil {
		t.Fatal(err)
	}
	// With a commit: the entry names it like Python's does.
	workspace := t.TempDir()
	git := filepath.Join(workspace, "chemotionapi", ".git")
	_ = os.MkdirAll(git, 0o755)
	_ = os.WriteFile(filepath.Join(git, "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644)
	for _, l := range [][3]string{
		{"sample-save-order", "chemotion_api", "Call save() before attach().\nSecond line – ü."},
		{"rdkit-import", "package", "Import Chem from rdkit."},
		{"sample-save-order", "chemotion_api", "Better: save() first – ü."},
	} {
		if _, err := SaveLesson(workspace, l[0], l[1], l[2]); err != nil {
			t.Fatal(err)
		}
	}
}
