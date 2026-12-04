package prompts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// The fixtures are written by go/testdata/compat/make_agent.py (see its docstring
// for the placeholder @AGENT@).

const placeholder = "@AGENT@"

var (
	agentDir string
	stateDir string
)

func TestMain(m *testing.M) {
	var err error
	if stateDir, err = os.MkdirTemp("", "prompts-test-"); err != nil {
		panic(err)
	}
	for _, name := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		os.Setenv(name, stateDir)
	}
	abs, err := filepath.Abs(filepath.Join("..", "..", "testdata", "compat", "agent"))
	if err != nil {
		panic(err)
	}
	if agentDir, err = filepath.EvalSymlinks(abs); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(stateDir)
	os.Exit(code)
}

func norm(s string) string {
	s = strings.ReplaceAll(s, agentDir, placeholder)
	if runtime.GOOS == "windows" {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	return s
}

type promptFixture struct {
	Lessons map[string]string `json:"lessons"`
	Cases   []struct {
		ID        string `json:"id"`
		Workspace string `json:"workspace"`
		Jupyter   bool   `json:"jupyter"`
		Developer bool   `json:"developer"`
		History   bool   `json:"history"`
		Headless  bool   `json:"headless"`
		Lessons   string `json:"lessons"`
		SHA       string `json:"sha256"`
		Chars     int    `json:"chars"`
		Text      string `json:"text"`
	} `json:"cases"`
}

func setLessons(t *testing.T, text string, present bool) {
	t.Helper()
	file := paths.LessonsFile()
	if !present {
		os.Remove(file)
		return
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCompatSystemPrompt: the system prompt is Python's, byte for byte, for every flag combination.
// G10 changed the fixture on purpose (regenerated from the Go output): the Results panel is gone, so
// the texts say the code and its results appear in the conversation under the assistant's message;
// the history texts describe the notebook files (G10 round 1).
func TestCompatSystemPrompt(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(agentDir, "prompts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx promptFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	workspaces := map[string]string{"full": "workspace", "branch": "workspace_branch", "bare": "workspace_bare"}
	full := 0
	for _, c := range fx.Cases {
		text, present := fx.Lessons[c.Lessons]
		setLessons(t, text, present)
		got := norm(SystemPrompt(Options{
			Workspace: filepath.Join(agentDir, workspaces[c.Workspace]),
			Jupyter:   c.Jupyter, Exchange: filepath.Join(agentDir, "exchange", "conv-1"),
			SkillsDir: filepath.Join(agentDir, "skills"),
			Developer: c.Developer,
			History:   c.History, HistoryDir: filepath.Join(agentDir, "history"),
			Headless: c.Headless,
		}))
		sum := sha256.Sum256([]byte(got))
		if hex.EncodeToString(sum[:]) != c.SHA {
			if c.Text != "" {
				t.Errorf("%s differs from Python:\n got: %q\nwant: %q", c.ID, got, c.Text)
			} else {
				t.Errorf("%s differs from Python (%d chars, want %d); `make_agent.py --prompt %s` (tag python-final) prints Python's", c.ID, len([]rune(got)), c.Chars, c.ID)
			}
			continue
		}
		if c.Text != "" {
			full++
			if got != c.Text {
				t.Errorf("%s: hash equal but text differs?", c.ID)
			}
		}
	}
	t.Logf("%d prompts identical to Python's (%d with full text in the fixture)", len(fx.Cases), full)
}

func TestCompatSelectionNote(t *testing.T) {
	var fx struct {
		Selection []struct {
			Texts []string `json:"texts"`
			Out   string   `json:"out"`
		} `json:"selection"`
		Constants map[string]any `json:"constants"`
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "misc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	for _, c := range fx.Selection {
		if got := SelectionNote(c.Texts); got != c.Out {
			t.Errorf("SelectionNote(%q) = %q, want %q", c.Texts, got, c.Out)
		}
	}
	if fx.Constants["SELECTION_NOTE"] != SelectionNoteHead {
		t.Errorf("SelectionNoteHead = %q", SelectionNoteHead)
	}
	if fx.Constants["ATTACHMENT_NOTE"] != AttachmentNote || fx.Constants["LESSON_REMINDER"] != LessonReminder {
		t.Error("shared constants differ")
	}
}

func TestReferenceReady(t *testing.T) {
	if !ReferenceReady(filepath.Join(agentDir, "workspace")) || ReferenceReady(filepath.Join(agentDir, "nowhere")) {
		t.Error("ReferenceReady")
	}
}
