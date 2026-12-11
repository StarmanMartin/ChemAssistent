package prompts

import (
	"os"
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

func TestSubagentPrompts(t *testing.T) {
	setLessons(t, "", false)
	base := SystemPrompt(opts(false))
	o := opts(false)
	o.Subagents = true
	main := SystemPrompt(o)
	if !strings.Contains(main, "`delegate_task`") || strings.Contains(base, "delegate_task") {
		t.Error("the main assistant's paragraph only with Subagents")
	}
	o = opts(false)
	o.SubagentIndex, o.SubagentTask = 2, "count the samples"
	child := SystemPrompt(o)
	for _, want := range []string{"You are subagent 2", "Your task: count the samples", "cannot delegate"} {
		if !strings.Contains(child, want) {
			t.Errorf("child prompt lacks %q", want)
		}
	}
	if strings.Contains(child, "`save_lesson`") || strings.Contains(child, "delegate_task") {
		t.Error("a child is told neither to save lessons nor to delegate")
	}
	// Same Jupyter/workspace parts: the child's prompt starts like the main one.
	if !strings.HasPrefix(child, base[:2000]) {
		t.Error("child prompt shares the main prompt's start")
	}
}

func TestChemotionMCPPromptSection(t *testing.T) {
	setLessons(t, "", false)
	base := SystemPrompt(opts(false))
	o := opts(false)
	o.ChemotionMCP = true
	got := SystemPrompt(o)
	i, j := strings.Index(got, "How you work with Chemotion:\n"), strings.Index(got, "- Prefer small read-only steps")
	if i < 0 || j < i {
		t.Fatal("section not found")
	}
	version := ""
	if k := strings.Index(base, "It runs Python code with the `chemotion_api` package"); k >= 0 {
		rest := base[k+len("It runs Python code with the `chemotion_api` package"):]
		version = rest[:strings.Index(rest, ". A")]
	}
	want := "How you work with Chemotion:\n" + strings.Replace(ChemotionMCPBullets, "{api_version}", version, 1)
	if !strings.Contains(want, "chemotion_find_operation") {
		t.Fatal("no find_operation bullet")
	}
	// {skills}{running} sit between the bullets and "Prefer small read-only steps".
	if !strings.HasPrefix(got[i:j], want) {
		t.Fatalf("section:\n%s", got[i:j])
	}
	if strings.Contains(got, "{api_version}") || strings.Contains(got, "The only way to read or change") {
		t.Error("placeholder or old bullet left")
	}
	// G19: the code-environment/element-loading bullets are shortened; the rest after them is as in skill mode.
	if strings.Contains(got, "Elements are loaded through collections") || !strings.Contains(got, ChemotionMCPSandbox) || !strings.Contains(got, "elements are loaded through collections") {
		t.Error("sandbox bullets")
	}
	if !strings.HasSuffix(got, base[strings.Index(base, "\n\nAnswer in the language"):]) &&
		!strings.HasSuffix(got, base[strings.Index(base, DesktopAnswers)-2:]) {
		t.Error("tail differs")
	}
}

// MCP mode lists the release's skills too (the model needs them for code no tool covers) and the app's own.
func TestChemotionMCPPromptSizes(t *testing.T) {
	setLessons(t, "", false)
	ws := t.TempDir()
	rel := filepath.Join(ws, SourceDir, "skills", "chemotion-api")
	if err := os.MkdirAll(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rel, "SKILL.md"), []byte("---\nname: chemotion-api\ndescription: write chemotion_api code\n---\n"+strings.Repeat("x", 50)), 0o644); err != nil {
		t.Fatal(err)
	}
	own := t.TempDir()
	if err := os.MkdirAll(filepath.Join(own, "jupyter-calculations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "jupyter-calculations", "SKILL.md"), []byte("---\ndescription: calculations\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o := Options{Workspace: ws, Jupyter: true, Exchange: t.TempDir(), SkillsDir: own}
	skill := SystemPrompt(o)
	o.ChemotionMCP = true
	mcp := SystemPrompt(o)
	// Today's (G18) MCP prompt: the old two bullets, the old skill list and tail.
	oldBullets := "- Read and change Chemotion data with the `chemotion_` tools: each call shows the user the\n" +
		"  chemotion_api code it runs (a logged-in `instance` is predefined: never log in, never ask for\n" +
		"  credentials, never use `requests` against the server directly) and returns its `result`.\n" +
		"  Find ids with the read tools before changing anything; a tool that deletes needs `confirm: true`.\n" +
		"- Only when no `chemotion_` tool fits, write the code yourself with `execute_python` (package\n" +
		"  `chemotion_api`{api_version}); read `CHEMOTION_API.md` first and never guess method names.\n"
	g18 := strings.NewReplacer("{intro}", DesktopIntro, "{api_version}", "", "{skills}", SkillLines(ws, own),
		"{running}", DesktopRunning, "{answers}", DesktopAnswers).Replace(
		SystemPromptTemplate[:strings.Index(SystemPromptTemplate, "- The only way")] + oldBullets +
			SystemPromptTemplate[strings.Index(SystemPromptTemplate, "{skills}{running}"):])
	t.Logf("system prompt chars: skill mode %d, MCP mode %d (G18 MCP mode: its Chemotion part alone %d)", len(skill), len(mcp), len(g18))
	if !strings.Contains(mcp, "chemotionapi/skills/chemotion-api") || !strings.Contains(mcp, "jupyter-calculations") {
		t.Error("skill lines in MCP mode")
	}
	// G20: the tools-first execute_python bullet and the collection-scope bullet make the MCP prompt a
	// little longer than the skill one (about 150 chars); it must stay close to it.
	if len(mcp) > len(skill)+250 {
		t.Errorf("MCP prompt %d much longer than skill prompt %d", len(mcp), len(skill))
	}
	// Compare the Chemotion part only (the shared remainder is identical): G18's bullets+skills+tail vs. now.
	part := func(p string) string {
		return p[strings.Index(p, "How you work with Chemotion:"):strings.Index(p, DesktopAnswers)]
	}
	// Kept about G18's size: the find_operation bullet replaces what the shorter sandbox bullet saves
	// (the element-loading hint stays; without it the benchmark's model guessed collection access).
	if len(part(mcp)) > len(part(g18))+300 { // G20: +300 for the two new bullets (tools first, collection scope)
		t.Errorf("MCP Chemotion part %d much longer than G18's %d", len(part(mcp)), len(part(g18)))
	}
	t.Logf("Chemotion part: MCP now %d, G18 %d", len(part(mcp)), len(part(g18)))
}
