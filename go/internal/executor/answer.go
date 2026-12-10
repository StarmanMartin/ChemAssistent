package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Targets of a request (PendingRequest.target).
const (
	TargetChemotion = "chemotion"
	TargetJupyter   = "jupyter"
	TargetJob       = "job"
	TargetMCP       = "mcp"
	TargetMCPAdd    = "mcp-add"
	TargetMCPRemove = "mcp-remove"
)

// NotApprovedText is what the agent hears when the approval function (headless) says no.
const NotApprovedText = "Not run: code execution was not approved by the caller."

// StoppedText is what the agent hears when the user stopped it while a request waited.
const StoppedText = "Not run: the user stopped the assistant."

// Request is one execute_* call after the user (or the approval function) decided about it.
type Request struct {
	Purpose string
	// Code is what runs: the model's code, or the user's edit of it.
	Code string
	// OriginalCode is the model's code when the user edited it ("" = not edited).
	OriginalCode string
	Target       string
	// Tool is the agent's name of an MCP tool (target "mcp").
	Tool string
}

func (r Request) edited() bool { return r.OriginalCode != "" && r.OriginalCode != r.Code }

// Result is what one run produced (app.py's outcome dict).
type Result struct {
	OK     bool
	Stdout string
	// Result is the `result` of a Chemotion snippet as JSON ("" or "null": not set).
	Result json.RawMessage
	// Value is the value of the last expression of a JupyterLab run.
	Value    string
	HasValue bool
	Error    string
	// NewKernel: the kernel is new (restarted), variables of earlier runs are gone.
	NewKernel bool
	// Job is the id of a started background job.
	Job         string
	NotebookURL string
	// Images are the PNG figures of a JupyterLab run (base64) for the card.
	Images []string
	// Figures, Saved, Uploaded and Downloaded are file names in the exchange folder.
	Figures, Saved, Uploaded, Downloaded []string
	Notes                                []string
	// Exchange is the local exchange folder.
	Exchange string
}

// Failure is a failed Result with a text.
func Failure(text string) Result { return Result{Error: text} }

// ExchangedFiles are the files of the run in the exchange folder, each once (app.exchanged_files).
func (r Result) ExchangedFiles() []string {
	if r.Exchange == "" {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for _, list := range [][]string{r.Figures, r.Saved, r.Uploaded, r.Downloaded} {
		for _, name := range list {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	for i, name := range names {
		names[i] = filepath.Join(r.Exchange, name)
	}
	return names
}

func hasResult(raw json.RawMessage) bool {
	s := string(bytes.TrimSpace(raw))
	return s != "" && s != "null"
}

// AnswerText is the text for the model after a run: RequestCard._answer_text.
func AnswerText(req Request, res Result) string {
	if isMCP(req.Target) {
		return mcpAnswerText(req, res)
	}
	if isChemotionTool(req) {
		return chemotionAnswerText(req, res)
	}
	var parts []string
	jupyter := req.Target == TargetJupyter || req.Target == TargetJob
	if req.edited() {
		parts = append(parts, "The user edited the code before running it. This code ran:\n```python\n"+req.Code+"\n```")
	}
	if res.NewKernel {
		parts = append(parts, "The JupyterLab kernel is new (restarted): variables of earlier runs are gone.")
	}
	started := res.OK && res.Job != ""
	if started {
		parts = append(parts, fmt.Sprintf("Background job %s started in a kernel of its own and runs on. "+
			"Do not wait or poll: end your answer now (tell the user what runs). When it ends, "+
			"a message with its outcome, printed output and new files arrives.", res.Job))
	} else if res.OK {
		parts = append(parts, tools.RanText)
	} else {
		parts = append(parts, tools.FailedText+"\n"+res.Error)
	}
	if strings.TrimFunc(res.Stdout, pyIsSpace) != "" {
		parts = append(parts, "Printed output:\n"+res.Stdout)
	}
	if res.OK && !started {
		switch {
		case jupyter:
			value := "none"
			if res.HasValue {
				value = res.Value
			}
			parts = append(parts, "Value of the last expression: "+value)
		case !hasResult(res.Result):
			parts = append(parts, "`result` was not set.")
		default:
			text, err := pyDumps(res.Result)
			if err != nil {
				text = string(res.Result)
			}
			parts = append(parts, "result = "+text)
		}
	}
	for _, e := range []struct {
		title string
		names []string
	}{
		{"Figures the user saw, saved in `exchange`", res.Figures},
		{"Saved in `exchange`", res.Saved},
		{"Sent from `exchange` to JupyterLab", res.Uploaded},
		{"New or changed in `exchange` from JupyterLab", res.Downloaded},
	} {
		if len(e.names) > 0 {
			parts = append(parts, e.title+": "+strings.Join(e.names, ", "))
		}
	}
	parts = append(parts, res.Notes...)
	parts = append(parts, "The user sees this output under the code in the conversation.")
	return tools.Clip(strings.Join(parts, "\n\n"))
}

// mcpAnswerText is RequestCard._mcp_answer_text (the MCP hub itself comes in G6).
func mcpAnswerText(req Request, res Result) string {
	var parts []string
	if req.edited() {
		parts = append(parts, "The user edited the JSON before confirming it. This was used:\n```json\n"+req.Code+"\n```")
	}
	if req.Target != TargetMCP {
		if res.OK {
			parts = append(parts, res.Stdout)
		} else {
			parts = append(parts, "Failed: "+res.Error)
		}
		return tools.Clip(strings.Join(parts, "\n\n"))
	}
	if res.OK {
		parts = append(parts, "The tool call succeeded.")
		if strings.TrimFunc(res.Stdout, pyIsSpace) != "" {
			parts = append(parts, "Output:\n"+res.Stdout)
		} else {
			parts = append(parts, "The tool returned no text.")
		}
		if hasResult(res.Result) {
			if text, err := pyDumps(res.Result); err == nil {
				parts = append(parts, "Structured result: "+text)
			}
		}
	} else {
		parts = append(parts, "The tool call failed:\n"+res.Error)
	}
	parts = append(parts, "The user sees this output under the code in the conversation.")
	return tools.Clip(strings.Join(parts, "\n\n"))
}

func isMCP(target string) bool {
	return target == TargetMCP || target == TargetMCPAdd || target == TargetMCPRemove
}

// pyIsSpace is Python's str.isspace for a character (str.strip()).
func pyIsSpace(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	return r >= 0x1c && r <= 0x1f
}

// Noun is what a card calls its content (app.TARGETS): "code", "tool call" or "change".
func Noun(target string) string {
	switch target {
	case TargetMCP:
		return "tool call"
	case TargetMCPAdd, TargetMCPRemove:
		return "change"
	}
	return "code"
}

// RejectedText is the answer when the user rejected the card (RequestCard.reject).
func RejectedText(target, reason string) string {
	reason = strings.TrimFunc(reason, pyIsSpace)
	text := "The user rejected the " + Noun(target) + "; it did not run. "
	if reason != "" {
		return text + "Reason: " + reason
	}
	return text + "No reason was given; ask the user what to do instead."
}

// cannotRunText is what an MCP target gets until the MCP hub exists (G6): headless.py's text
// (after its "The code failed:").
func cannotRunText(target string) string {
	return "The headless interface cannot run " + pyfmt.Quote(target) + " code."
}
