// Package prompts builds the agent's system prompt and holds the texts the
// agent and the app use from workspace.py (port of workspace.py without
// command(), which starts Python scripts and is not ported).
//
// The prompt is assembled exactly like Python's system_prompt(): the same
// bytes for the same inputs (compat tests against fixtures Python wrote). The
// workspace, the app's skills folder and the history folder are parameters,
// never globals; the lessons come from the lessons file of the state dir.
package prompts

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Names inside the workspace.
const (
	Reference = "CHEMOTION_API.md"
	SourceDir = "chemotionapi"
)

// Shared with the agent loop (defined in package tools).
const (
	AttachmentNote = tools.AttachmentNote
	StoppedNote    = tools.StoppedNote
	RanText        = tools.RanText
	FailedText     = tools.FailedText
	LessonReminder = tools.LessonReminder
)

// ReferenceReady reports whether the workspace has the API reference.
func ReferenceReady(workspace string) bool {
	info, err := os.Stat(filepath.Join(workspace, Reference))
	return err == nil && info.Mode().IsRegular()
}

// SelectionNote is workspace.selection_note: the note for the selected
// elements/collections (explorer mention texts), "" without any.
func SelectionNote(texts []string) string {
	if len(texts) == 0 {
		return ""
	}
	lines := make([]string, len(texts))
	for i, text := range texts {
		lines[i] = "- " + text
	}
	return SelectionNoteHead + strings.Join(lines, "\n")
}

// SkillLines is workspace.skill_lines: chemotionapi's skills
// (skills/<name>/SKILL.md with name and description in the front matter) as
// prompt lines; the agent reads them on demand. skillsDir != "" adds the app's
// own skills (by absolute path), as with JupyterLab.
func SkillLines(workspace, skillsDir string) string { return skillLines(workspace, skillsDir, false) }

// skillLines is SkillLines; noRelease leaves out the chemotion_api release's skills (G19: with the
// chemotion_ tools they are about writing code the conversation does not write).
func skillLines(workspace, skillsDir string, noRelease bool) string {
	workspace = filepath.Clean(workspace)
	var skills []string
	for i, base := range []string{filepath.Join(workspace, SourceDir, "skills"), skillsDir} {
		if base == "" || (i == 0 && noRelease) {
			continue
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(base, name, "SKILL.md")); err == nil {
				skills = append(skills, filepath.Join(base, name, "SKILL.md"))
			}
		}
	}
	var lines strings.Builder
	for _, skill := range skills {
		text, err := tools.ReadText(skill)
		if err != nil {
			continue
		}
		meta := map[string]string{}
		if strings.HasPrefix(text, "---") {
			for _, line := range tools.PySplitlines(strings.SplitN(text, "---", 3)[1]) {
				key, value, _ := strings.Cut(line, ":")
				meta[tools.PyStrip(key)] = tools.PyStrip(value)
			}
		}
		shown := skill
		if rel, err := filepath.Rel(workspace, skill); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			shown = filepath.ToSlash(rel)
		} else if real, err := filepath.EvalSymlinks(skill); err == nil {
			shown, _ = filepath.Abs(real)
		}
		description := meta["description"]
		if description == "" {
			description = meta["name"]
		}
		if description == "" {
			description = filepath.Base(filepath.Dir(skill))
		}
		lines.WriteString("  - `" + shown + "`: " + description + "\n")
	}
	if lines.Len() == 0 {
		return ""
	}
	return "- Skills: guides with tested patterns. Read the matching one with `read_file`\n" +
		"  before writing code (it may point to files in its references/ directory):\n" + lines.String()
}

// Options are the arguments of workspace.system_prompt.
type Options struct {
	// Workspace is whose tag and skills are named (required).
	Workspace string
	// Jupyter: JupyterLab is on; Exchange is the conversation's local exchange folder.
	Jupyter  bool
	Exchange string
	// SkillsDir is the app's own skills folder, listed with JupyterLab.
	SkillsDir string
	// Developer: developer mode (report_api_bug).
	Developer bool
	// History: the setting history_access (HistoryDir is then a root of the file tools).
	History    bool
	HistoryDir string // default paths.HistoryDir()
	// Headless: the headless package (no window, no save_lesson).
	Headless bool
	// Subagents (G14): the main assistant may delegate (a paragraph on when to). Zero = off.
	Subagents bool
	// SubagentIndex > 0: this is the system prompt of subagent number SubagentIndex working on
	// SubagentTask (no delegation paragraph, no lesson/MCP-management instructions, an addendum).
	SubagentIndex int
	SubagentTask  string
	// ChemotionMCP (G18): the chemotion_ tools are offered; the first two bullets about Chemotion
	// change (ChemotionMCPBullets). Zero = off, the recorded prompts stay byte-identical.
	ChemotionMCP bool
}

// SystemPrompt is workspace.system_prompt.
func SystemPrompt(o Options) string {
	tag, branch := apiversions.InstalledTag(o.Workspace), apiversions.InstalledBranch(o.Workspace)
	version := ""
	switch {
	case branch != "":
		version = " (branch " + branch + ")"
	case tag != "":
		version = " (tag " + tag + ")"
	}
	intro, running, answers := DesktopIntro, DesktopRunning, DesktopAnswers
	if o.Headless {
		intro, running, answers = HeadlessIntro, HeadlessRunning, HeadlessAnswers
	}
	skillsDir := ""
	if o.Jupyter {
		skillsDir = o.SkillsDir
	}
	template := SystemPromptTemplate
	if o.ChemotionMCP {
		template = chemotionMCPTemplate()
	}
	prompt := strings.NewReplacer(
		"{intro}", intro, "{api_version}", version, "{skills}", skillLines(o.Workspace, skillsDir, o.ChemotionMCP),
		"{running}", running, "{answers}", answers,
	).Replace(template)
	if o.Jupyter {
		jobs := JupyterJobsText
		if o.Headless {
			jobs = HeadlessJupyterJobsText
		}
		prompt += strings.NewReplacer("{exchange}", filepath.Clean(o.Exchange), "{jobs}", jobs).Replace(JupyterPromptTemplate)
	} else {
		prompt += NoJupyterPrompt
	}
	if o.Developer {
		label := apiversions.InstalledLabel(o.Workspace)
		if label == "" {
			label = "unknown"
		}
		prompt += strings.Replace(DeveloperPromptTemplate, "{api_version}", label, 1)
	}
	if o.History {
		dir := o.HistoryDir
		if dir == "" {
			dir = paths.HistoryDir()
		}
		prompt += strings.Replace(HistoryPromptTemplate, "{history}", dir, 1)
	}
	prompt += PapersPrompt
	child := o.SubagentIndex > 0
	if !o.Headless && !child {
		prompt += MCPPrompt
	}
	if o.Subagents && !child {
		prompt += SubagentsPrompt
	}
	learned := lessons.PromptSection() // not formatted: lessons may contain braces
	if !o.Headless && !child {
		prompt += LessonsPrompt
	}
	if learned != "" {
		prompt += LessonsHeader + learned + "\n"
	}
	if child {
		prompt += SubagentAddendum(o.SubagentIndex, o.SubagentTask)
	}
	return prompt
}

// SubagentsPrompt (G14) tells the main assistant when to use delegate_task.
const SubagentsPrompt = "\n## Subagents\n" +
	"- `delegate_task` hands a self-contained part of the work to a subagent with its own context and the same\n" +
	"  tools. Use it for independent parts that can run in parallel (several calls in one message run at once, at\n" +
	"  most 3) or to keep long detail (a long document, many elements) out of this conversation. Give each a\n" +
	"  complete `task` (it has not seen this conversation) and the ids/paths in `context`. Do not delegate small\n" +
	"  or strictly sequential steps: do those yourself. Check what it reports before you rely on it.\n"

// SubagentAddendum (G14) is appended to a subagent's system prompt.
func SubagentAddendum(index int, task string) string {
	text := "\n## You are subagent " + strconv.Itoa(index) + "\n" +
		"- You work on one task delegated by the main assistant; do only that task. You cannot delegate and have\n" +
		"  no save_lesson. The user sees your code and confirms it as usual.\n" +
		"- Finish with a concise, complete answer for the main assistant: results, ids, file paths, and what\n" +
		"  failed. The main assistant sees only that answer, not your steps.\n"
	if task != "" {
		text += "- Your task: " + task + "\n"
	}
	return text
}

// chemotionMCPTemplate is SystemPromptTemplate with its first two Chemotion bullets (from "- The only
// way" up to the "{skills}{running}" line) replaced by ChemotionMCPBullets, and the bullets about the
// code's environment and loading elements (from "- `execute_python` runs in the app's" up to the blank
// line before {answers}) replaced by ChemotionMCPSandbox.
func chemotionMCPTemplate() string {
	const first = "- The only way to read or change data in Chemotion"
	const env = "- `execute_python` runs in the app's own Python environment"
	const tail = "\n\n{answers}"
	i, j := strings.Index(SystemPromptTemplate, first), strings.Index(SystemPromptTemplate, "{skills}{running}")
	k, l := strings.Index(SystemPromptTemplate, env), strings.Index(SystemPromptTemplate, tail)
	if i < 0 || j < i || k < j || l < k {
		return SystemPromptTemplate
	}
	return SystemPromptTemplate[:i] + ChemotionMCPBullets + SystemPromptTemplate[j:k] + ChemotionMCPSandbox + SystemPromptTemplate[l:]
}
