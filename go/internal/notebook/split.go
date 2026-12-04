package notebook

import (
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// ReportSeparator joins several job reports in one message to the agent.
const ReportSeparator = "\n\n---\n\n"

// UserParts is what a user message of the agent's message list says.
type UserParts struct {
	// Skip: view_page's images, not typed by the user (the tool call has its note).
	Skip bool
	// Stopped: the note the app adds after too many tool calls.
	Stopped bool
	// Reports are the job reports at the start of the message (each a whole report).
	Reports []string
	// HasUser: the user typed something (or attached something) with it.
	HasUser  bool
	Typed    string
	Paths    []string
	Selected []string
}

// SplitUser takes a user message of the agent apart (the replay's and the notebook's view of it).
func SplitUser(text string) UserParts {
	var p UserParts
	if strings.HasPrefix(text, tools.ImagesNote) {
		p.Skip = true
		return p
	}
	if text == tools.StoppedNote {
		p.Stopped = true
		return p
	}
	if strings.HasPrefix(text, jobs.ReportHeader) {
		reports, rest, _ := strings.Cut(text[len(jobs.ReportHeader):], jobs.UserText)
		p.Reports = strings.Split(reports, ReportSeparator)
		if rest == "" {
			return p
		}
		text = rest
	}
	typed, listed, _ := strings.Cut(text, tools.AttachmentNote)
	for _, line := range tools.PySplitlines(listed) {
		if strings.HasPrefix(line, "- ") {
			path, _, _ := strings.Cut(line[2:], " (")
			p.Paths = append(p.Paths, strings.TrimRight(path, "/\\"))
		}
	}
	typed, selection, _ := strings.Cut(typed, prompts.SelectionNoteHead)
	for _, line := range tools.PySplitlines(selection) {
		if strings.HasPrefix(line, "- ") {
			p.Selected = append(p.Selected, line[2:])
		}
	}
	p.HasUser, p.Typed = true, typed
	return p
}
