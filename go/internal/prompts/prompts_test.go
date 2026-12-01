package prompts

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
)

func opts(headless bool) Options {
	return Options{Workspace: filepath.Join(agentDir, "workspace"), Headless: headless}
}

func TestLessonsReachTheSystemPrompt(t *testing.T) {
	setLessons(t, "", false)
	prompt := SystemPrompt(opts(false))
	if !strings.Contains(prompt, "save_lesson") || strings.Contains(prompt, "Lessons from earlier conversations") {
		t.Error("without lessons")
	}
	if _, err := lessons.SaveLesson(filepath.Join(agentDir, "workspace"), "braces-ok", "package", "Use {'a': 1} and {0}."); err != nil {
		t.Fatal(err)
	}
	prompt = SystemPrompt(opts(false))
	if !strings.Contains(prompt, "Lessons from earlier conversations") || !strings.Contains(prompt, "Use {'a': 1} and {0}.") {
		t.Error("with a lesson")
	}
	// Headless: the lessons are read, the instruction to save them is not.
	if headless := SystemPrompt(opts(true)); !strings.Contains(headless, "Use {'a': 1} and {0}.") || strings.Contains(headless, "`save_lesson`") {
		t.Error("headless")
	}
	setLessons(t, "", false)
}

func TestThePromptSaysToLookAtDrawnStructures(t *testing.T) {
	setLessons(t, "", false)
	for _, headless := range []bool{false, true} {
		prompt := SystemPrompt(opts(headless))
		if !strings.Contains(prompt, "--- page n of m ---") || !strings.Contains(prompt, "`view_page`") ||
			!strings.Contains(prompt, "Never present a structure you derived from the text alone") {
			t.Errorf("headless=%v", headless)
		}
	}
}

func TestSkillLinesNeedSkills(t *testing.T) {
	if got := SkillLines(filepath.Join(agentDir, "workspace_bare"), ""); got != "" {
		t.Errorf("%q", got)
	}
	got := SkillLines(filepath.Join(agentDir, "workspace"), filepath.Join(agentDir, "skills"))
	if !strings.Contains(got, "`chemotionapi/skills/alpha-skill/SKILL.md`: Alpha: how to do alpha things (äöü)") ||
		!strings.Contains(got, filepath.Join("calc-skill", "SKILL.md")+"`: Calculations in JupyterLab") {
		t.Errorf("%q", got)
	}
}
