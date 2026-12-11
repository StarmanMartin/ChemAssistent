// Package tools holds what the model may call besides the chat itself: the
// tool definitions (agent.py's execute_python_tool, build_tools, ...), the
// read-only file tools on the conversation's roots (read_file, grep,
// list_files, view_page), and the small helpers around them (Clip,
// ToolSummary, MCPCommand, MCPServerEntry, DescribeAttachment).
//
// A tool definition is plain JSON-ready data (Tool = map[string]any), exactly
// the OpenAI "tools" entry; encoded with sorted keys it equals Python's
// json.dumps(sort_keys=True) byte for byte (compat tests). Nothing here
// starts a program, touches the network or reads a global: the workspace and
// the app's skills folder are always parameters.
package tools

import (
	"fmt"
	"sort"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/documents"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
)

// Limits of agent.py.
const (
	MaxAnswerChars  = 20000
	MaxRounds       = 40
	MaxReadLines    = 400
	MaxToolChars    = 40000
	MaxGrepMatches  = 100
	MaxListEntries  = 300
	MaxGrepFiles    = 5000
	MaxGrepPDFs     = 50
	MaxInlineImages = 4
)

// Texts of agent.py shared with the loop and the app.
const (
	// AttachmentNote is appended to a user message with attachments.
	AttachmentNote = "\n\nAttached by the user (read them with read_file / list_files / grep by these " +
		"absolute paths; execute_python code can open them, e.g. to upload a file to " +
		"Chemotion):\n"
	// StoppedNote is the text after MaxRounds tool rounds.
	StoppedNote = "(Stopped after many tool calls.)"
	// ImagesNote is the first text part of the user message that carries view_page's images.
	ImagesNote = "(Images requested with view_page, not typed by the user.)"
	// RanText starts the app's verdict of a successful execute_* call.
	RanText = "The code ran successfully."
	// FailedText is what a failed call's answer contains.
	FailedText = "The code failed:"
	// LessonReminder is added to the first successful answer after a failed one.
	LessonReminder = "An earlier snippet in this turn failed and this one worked. If the failure came from a " +
		"non-obvious behaviour of chemotion_api, a package, JupyterLab or this app (not a typo " +
		"or a wrong guess), record what works with save_lesson."
)

// MCPToolPrefix starts the agent's names of MCP tools.
const MCPToolPrefix = "mcp__"

// Tool is one entry of the request's "tools": {"type": "function", "function": {...}}.
type Tool = map[string]any

// obj and friends keep the definitions readable.
type obj = map[string]any

func function(name, description string, parameters obj) Tool {
	return Tool{"type": "function", "function": obj{"name": name, "description": description, "parameters": parameters}}
}

func params(properties obj, required ...string) obj {
	p := obj{"type": "object", "properties": properties}
	if required != nil {
		p["required"] = required
	}
	return p
}

// ToolName is the function name of a tool.
func ToolName(t Tool) string {
	if f, ok := t["function"].(obj); ok {
		name, _ := f["name"].(string)
		return name
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

const approvalByProgram = "The calling program's approval function decides whether the code runs; it may " +
	"reject it."

// ExecutePythonTool is the execute_python tool for one auto-run mode ("off",
// "readonly", "always"; anything else counts as "off"): what the description
// says about running depends on it. headless: the caller's approval function decides.
func ExecutePythonTool(mode string, headless bool) Tool {
	return executePythonTool(mode, headless, false)
}

// ChemotionMCPNote is the sentence execute_python's description gains when the chemotion_ tools are
// offered (Options.ChemotionMCP).
const ChemotionMCPNote = " Use this tool only for what no `chemotion_` tool covers; try `chemotion_find_operation` first."

func executePythonTool(mode string, headless, chemotionMCP bool) Tool {
	var confirm string
	switch {
	case headless:
		confirm = approvalByProgram
	case mode == "readonly":
		confirm = "Read-only code (fetching data only) runs automatically; code that creates, changes " +
			"or deletes data, or writes files, waits for the user to confirm it in the " +
			"conversation; they may edit it first or reject it with a reason."
	case mode == "always":
		confirm = "The code runs automatically; the user still sees it in the conversation. Prefer " +
			"read-only code, and be careful with anything that changes or deletes data."
	default:
		confirm = "The user sees the code in the conversation and must confirm it before it runs; " +
			"they may edit it first or reject it with a reason."
	}
	tail := " Assign what the user should see to `result`. The answer contains the printed " +
		"output, `result` as JSON, the error traceback, or the user's reason for rejecting " +
		"the code."
	if headless {
		tail = " Assign the data you need to `result`. The answer contains the printed output, " +
			"`result` as JSON, the error traceback, or that the code was not approved."
	}
	note := ""
	if chemotionMCP {
		note = ChemotionMCPNote
	}
	return function("execute_python",
		"Run Python code against the user's Chemotion ELN with the chemotion_api package. "+
			"A logged-in `instance` (chemotion_api.Instance) is predefined; never log in. "+
			"Only chemotion_api and the standard library are available: never install packages "+
			"or start other programs (pip, subprocess) here. "+confirm+tail+note,
		params(obj{
			"purpose": obj{"type": "string", "description": "One short sentence for the user: what the code does and " +
				"whether it changes data."},
			"code": obj{"type": "string", "description": "Python source."},
		}, "purpose", "code"))
}

// ExecuteJupyterTool is execute_jupyter: only "always" runs it without
// confirmation (the read-only check knows only Chemotion code).
func ExecuteJupyterTool(mode string, headless bool) Tool {
	var confirm string
	switch {
	case headless:
		confirm = approvalByProgram
	case mode == "always":
		confirm = "The code runs automatically; the user still sees it in the conversation."
	default:
		confirm = "The user sees the code in the conversation and must confirm it before it runs; " +
			"they may edit it first or reject it with a reason."
	}
	return function("execute_jupyter",
		"Run Python code in the user's JupyterLab, in the kernel of this conversation's "+
			"notebook (variables persist between calls), for analyses Chemotion cannot do: "+
			"RDKit, pandas, numpy, plots, spectra. `exchange` (pathlib.Path) is predefined: the "+
			"folder shared with execute_python; read input from it, save files (figures, CSV, "+
			"JSON) there to hand them back. Never redefine `exchange` or use paths of the "+
			"user's computer: JupyterLab may run elsewhere. No access to Chemotion from here. "+
			confirm+
			" The answer contains printed output, the value of the last expression, the error "+
			"traceback, which figures the user saw, and which files were exchanged.",
		params(obj{
			"purpose": obj{"type": "string", "description": "One short sentence for the user: what the code does."},
			"code":    obj{"type": "string", "description": "Python source (IPython: %pip and display() work)."},
		}, "purpose", "code"))
}

// StartJupyterJobTool is start_jupyter_job; confirmation as for execute_jupyter.
func StartJupyterJobTool(mode string) Tool {
	confirm := "The user sees the code in the conversation and must confirm it before it starts; " +
		"they may edit it first or reject it with a reason."
	if mode == "always" {
		confirm = "It starts automatically; the user still sees the code in the conversation."
	}
	return function("start_jupyter_job",
		"Start a long calculation in JupyterLab as a background job: for anything that may take "+
			"longer than a few minutes (hours or days are fine). It runs in a NEW kernel of its own, "+
			"so variables of execute_jupyter runs do not exist there: the code must import "+
			"everything and read its input from files in `exchange` (predefined pathlib.Path, as in "+
			"execute_jupyter) and save every result there (JSON/CSV, figures as PNG). Printed output "+
			"is kept as the job's log, so print progress. "+confirm+
			" The answer only says that the job started. Do not wait for it or poll it: finish your "+
			"answer to the user (say what runs and that you continue when it is done). When the job "+
			"ends you get a message with its outcome, printed output and new files, and continue then.",
		params(obj{
			"purpose": obj{"type": "string", "description": "One short sentence for the user: what the job computes."},
			"code":    obj{"type": "string", "description": "Self-contained Python source (IPython)."},
		}, "purpose", "code"))
}

// JupyterJobsTool is jupyter_jobs.
func JupyterJobsTool() Tool {
	return function("jupyter_jobs",
		"The background jobs of this conversation: state, run time and, for running jobs, "+
			"their latest printed output. Only when the user asks how a job is doing; you are "+
			"told anyway when a job ends.",
		params(obj{}))
}

// SaveLessonTool is save_lesson (not offered headless).
func SaveLessonTool() Tool {
	return function("save_lesson",
		"Record a lesson for all later conversations (they get it in their instructions): after a "+
			"snippet failed because of a non-obvious behaviour of chemotion_api, a package, JupyterLab or "+
			"this app, and you found what works. Not for your own typos. Only how the tools behave, never "+
			"data from Chemotion or about the user. The same key replaces a lesson; `remove` deletes one. "+
			"The user sees every lesson and can edit them.",
		params(obj{
			"key": obj{"type": "string",
				"description": "Short slug naming the lesson, e.g. sample-save-needs-collection."},
			"topic": obj{"type": "string", "enum": append([]string(nil), lessons.Topics...)},
			"text": obj{"type": "string",
				"description": fmt.Sprintf("What fails, why, and the working call (at most %d characters, Markdown).",
					lessons.MaxLessonChars)},
			"remove": obj{"type": "boolean", "description": "Delete the lesson `key` instead (it was wrong)."},
		}, "key"))
}

// ReportAPIBugTool is report_api_bug (developer mode only).
func ReportAPIBugTool() Tool {
	return function("report_api_bug",
		"Report a bug in chemotion_api as an issue of its GitHub repository (developer mode). Use it "+
			"for every bug you find in chemotion_api (wrong results, exceptions from correct calls, "+
			"methods that do not work as documented), once you are sure it is the package's fault and not "+
			"your code. The app adds the date, the AI model, the Chemotion instance (URL, version) and the "+
			"chemotion_api branch itself. The issue is public: no data from Chemotion (names, ids, "+
			"values of the user's elements), no credentials, nothing about the user; use placeholders.",
		params(obj{
			"title": obj{"type": "string", "description": "Short summary of the bug."},
			"description": obj{"type": "string",
				"description": "Markdown: what you did, a minimal code snippet that reproduces " +
					"it, the expected and the actual behaviour (with the traceback), " +
					"and the cause in the source if you found it."},
		}, "title", "description"))
}

// DelegateToolName is the name of the subagent tool (G14).
const DelegateToolName = "delegate_task"

// DelegateTaskTool is delegate_task (G14, owner T38): hands a self-contained task to a subagent.
func DelegateTaskTool() Tool {
	return function(DelegateToolName,
		"Hand a self-contained part of the work to a subagent: a helper with its own context and the "+
			"same tools as you (it cannot delegate further). Use it for independent parts that can run in "+
			"parallel (several delegate_task calls in one message run at once, at most 3) or to keep long "+
			"detail out of this conversation, e.g. reading a long document or exploring many elements. "+
			"Do not use it for small or strictly sequential steps. The subagent's code needs the user's "+
			"approval as usual. It starts without your conversation, so `task` must say everything it needs; "+
			"the answer is its final report.",
		params(obj{
			"task": obj{"type": "string", "description": "What the subagent should do and what it should report " +
				"back; self-contained."},
			"context": obj{"type": "string", "description": "Facts it needs: ids, names, file paths, " +
				"results so far."},
		}, "task"))
}

// ReadOnlyTools are read_file, grep and list_files.
func ReadOnlyTools() []Tool {
	return []Tool{
		function("read_file",
			fmt.Sprintf("Read a text file of the workspace or one the user attached, with line "+
				"numbers, at most %d lines per call. A PDF gives its text, each "+
				"page after a line \"--- page n of m ---\".", MaxReadLines),
			params(obj{
				"path": obj{"type": "string", "description": "Path relative to the workspace, or the " +
					"absolute path of an attachment."},
				"offset": obj{"type": "integer", "description": "First line (1-based), default 1."},
				"limit":  obj{"type": "integer", "description": fmt.Sprintf("Number of lines, default %d.", MaxReadLines)},
			}, "path")),
		function("grep",
			"Search the workspace or an attachment with a regular expression ("+GrepSyntax+
				", case-insensitive). Returns path:line: text; in a PDF path:line (page n): "+
				"text, where line is read_file's line number.",
			params(obj{
				"pattern": obj{"type": "string"},
				"path": obj{"type": "string", "description": "File or directory, default the whole workspace. " +
					"Attachments by absolute path."},
				"glob": obj{"type": "string", "description": "File name filter, e.g. *.py"},
			}, "pattern")),
		function("list_files",
			"List a directory of the workspace or an attached folder (directories end with /).",
			params(obj{
				"path": obj{"type": "string", "description": "Default: the workspace root. " +
					"Attachments by absolute path."},
			})),
	}
}

// ViewPageTool is view_page (for a model that perhaps takes images).
func ViewPageTool() Tool {
	return function("view_page",
		"Look at a page of a PDF the user attached, or at an attached picture (PNG, JPEG, "+
			"WEBP, GIF), as an image. The text of a PDF (read_file) has no drawn structures, "+
			"reaction schemes, figures or the layout of tables: look at them before deriving "+
			"structures, substitution patterns or stereochemistry. `region` shows a part of the "+
			fmt.Sprintf("page larger, for small print. At most %d images per step.", MaxInlineImages),
		params(obj{
			"path": obj{"type": "string", "description": "Absolute path of the attachment."},
			"page": obj{"type": "integer", "description": "Page of a PDF, 1-based (read_file's " +
				"\"--- page n of m ---\" lines)."},
			"region": obj{"type": "string", "enum": append([]string(nil), documents.RegionNames...),
				"description": "Part of the page, default full."},
		}, "path"))
}

// MCPAdminTools are list_mcp_servers, add_mcp_server and remove_mcp_server
// (offered only in a turn whose message starts with "/mcp").
func MCPAdminTools() []Tool {
	return []Tool{
		function("list_mcp_servers",
			"List the MCP servers saved in the settings: name, command or URL, and whether "+
				"they run in this conversation with which tools. Values of env and headers are "+
				"not shown.",
			params(obj{})),
		function("add_mcp_server",
			"Add an MCP server to the settings (the same name replaces one). Either `command` (+ `args`, "+
				"`env`) for a server program speaking MCP on stdio, or `url` (+ `headers`) for a remote "+
				"server (Streamable HTTP). You cannot install software: use a command that fetches the "+
				"server itself, e.g. command `npx` with args [\"-y\", \"<npm package>\", ...] (Node.js), "+
				"`uvx` with [\"<PyPI package>\", ...] (Python, uv) or `docker` with [\"run\", \"-i\", \"--rm\", "+
				"\"<image>\"]. The user sees the entry in the conversation and must confirm it (they may edit "+
				"it); the app then starts the server and saves it only if it starts and lists its tools. "+
				"The answer names its tools (mcp__<name>__<tool>), or the error, e.g. the server's output.",
			params(obj{
				"name": obj{"type": "string", "description": "Short name: letters, digits, - and _ (no " +
					"double underscore), e.g. filesystem."},
				"command": obj{"type": "string", "description": "The program, e.g. npx, uvx, docker."},
				"args":    obj{"type": "array", "items": obj{"type": "string"}, "description": "Its arguments."},
				"env": obj{"type": "object", "additionalProperties": obj{"type": "string"},
					"description": "Environment variables, e.g. an API key the user gave you."},
				"url": obj{"type": "string", "description": "Instead of command: the server's URL."},
				"headers": obj{"type": "object", "additionalProperties": obj{"type": "string"},
					"description": "HTTP headers for `url`, e.g. Authorization."},
			}, "name")),
		function("remove_mcp_server",
			"Remove an MCP server from the settings and from this conversation; the user "+
				"confirms it in the conversation.",
			params(obj{"name": obj{"type": "string"}}, "name")),
	}
}

// IsMCPAdminTool reports whether name is one of MCPAdminTools.
func IsMCPAdminTool(name string) bool {
	return name == "list_mcp_servers" || name == "add_mcp_server" || name == "remove_mcp_server"
}

// Options are the flags of agent.build_tools().
type Options struct {
	Mode      string // auto-run mode: off, readonly, always
	Jupyter   bool   // JupyterLab configured: execute_jupyter (+ jobs unless Headless)
	Developer bool   // developer mode: report_api_bug
	Headless  bool   // headless.py: no job tools, no save_lesson, the caller's approval text
	Vision    bool   // the model (perhaps) takes images: view_page (Python's default is true)
	// Subagents (G14): offer delegate_task. Zero value = off, so the recorded Python tool lists stay byte-identical.
	Subagents bool
	// Subagent (G14): the tools of a subagent: no delegate_task, no save_lesson (no MCP admin tools are
	// ever added to a child by the agent).
	Subagent bool
	// ChemotionMCP (G18): the chemotion_ tools are offered; execute_python's description says so.
	// Zero = off, so the recorded Python tool lists stay byte-identical.
	ChemotionMCP bool
}

// ChemotionPrefix starts the name of every tool made from a chemotion_api MCP catalog entry (owner T45).
const ChemotionPrefix = "chemotion_"

// ChemotionEffectSuffix is what a tool's description says about its effect ("" for an unknown one).
func ChemotionEffectSuffix(effect string) string {
	switch effect {
	case chemmcp.EffectRead:
		return " (Reads only.)"
	case chemmcp.EffectWrite:
		return " (Changes data; the user confirms.)"
	case chemmcp.EffectDestructive:
		return " (Deletes or transfers data; the user always confirms; pass confirm: true.)"
	}
	return ""
}

// ChemotionTool is the OpenAI function definition of a catalog tool: the name with ChemotionPrefix,
// the catalog's description plus the effect, the catalog's input schema as the parameters.
func ChemotionTool(t chemmcp.Tool) Tool {
	params := t.InputSchema
	if params == nil {
		params = obj{"type": "object", "properties": obj{}}
	}
	return Tool{"type": "function", "function": obj{
		"name": ChemotionPrefix + t.Name, "description": t.Description + ChemotionEffectSuffix(t.Effect),
		"parameters": params}}
}

// BuildTools is the model's tool list for the options: execute_python (and
// the JupyterLab tools), the read-only tools, view_page, save_lesson except
// headless, report_api_bug in developer mode.
func BuildTools(o Options) []Tool {
	var list []Tool
	switch {
	case !o.Jupyter:
		list = append(list, executePythonTool(o.Mode, o.Headless, o.ChemotionMCP))
	case o.Headless: // no background jobs: nothing would deliver their reports
		list = append(list, executePythonTool(o.Mode, true, o.ChemotionMCP), ExecuteJupyterTool(o.Mode, true))
	default:
		list = append(list, executePythonTool(o.Mode, false, o.ChemotionMCP), ExecuteJupyterTool(o.Mode, false),
			StartJupyterJobTool(o.Mode), JupyterJobsTool())
	}
	if o.Subagents && !o.Subagent {
		list = append(list, DelegateTaskTool())
	}
	list = append(list, ReadOnlyTools()...)
	if o.Vision {
		list = append(list, ViewPageTool())
	}
	if !o.Headless && !o.Subagent {
		list = append(list, SaveLessonTool())
	}
	if o.Developer {
		list = append(list, ReportAPIBugTool())
	}
	return list
}

// GrepSyntax names grep's pattern syntax in its tool description. The Go port
// matches with RE2 (owner decision, 2026-12-01: no regexp2 dependency), which
// has no look-around and no back-references, so the description says so
// instead of Python's "Python syntax" (PythonGrepSyntax) — the one deliberate
// difference to Python's tool definitions.
const (
	GrepSyntax       = "RE2 syntax: like Python's re, but without look-around and back-references"
	PythonGrepSyntax = "Python syntax"
)
