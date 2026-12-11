package tools

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// Handlers of the tools that are no file tools and no code cards: what
// Agent._dispatch does for them in the Python app, down to the answer text.
//
// How the loop uses them (the checks of whether a tool exists for this
// conversation stay in the loop, as in Python):
//
//	save_lesson      (not headless)             text := SaveLesson(args, workspace, event)
//	report_api_bug   (config.DeveloperMode)     text := ReportAPIBug(args, cfg, opt, event)
//	jupyter_jobs     (jupyter && jobs != nil)   text := JupyterJobs(args, info, event)
//	execute_*        (see ExecuteCall)          call, text := ExecuteCall(name, args, jupyter)
//	mcp__<s>__<t>    (hub has the tool)         MCPToolCall(name, rawArgs, args)
//	add/remove_mcp_server (hub, admin turn)     MCPAdminCall(name, rawArgs, args)
//	list_mcp_servers (hub, admin turn)          event(ToolSummary(...)) then hub.Describe()
//	anything else                               UnknownTool(name, names)
//
// `args` is the decoded `arguments` object of the tool call (numbers as
// json.Number or float64, like for Sandbox.Call); `rawArgs` the JSON text the
// model sent (kept for the key order of nested objects). `event` may be nil;
// it is called with the tool's summary (ToolSummary) at the point where
// Python emits the "tool" event, i.e. the loop passes
// `func(s string) { emit("tool", s) }`. A Python OSError/ValueError becomes
// "Error: <message>"; the message of an OS error is Go's, not Python's.

// argText is str(arguments.get(key) or "").
func argText(args map[string]any, key string) string {
	if v := args[key]; truthy(v) {
		return pyfmt.Str(v)
	}
	return ""
}

func announce(event func(string), name string, args map[string]any) {
	if event != nil {
		event(ToolSummary(name, args))
	}
}

// SaveLesson is the save_lesson tool: with a truthy `remove` the lesson `key`
// is deleted, else key/topic/text are saved (`workspace` names the
// chemotionapi commit in the entry). The tool event is emitted only when the
// answer starts with "Lesson " (saved or removed): refusals stay out of the chat.
func SaveLesson(args map[string]any, workspace string, event func(string)) string {
	key := argText(args, "key")
	var answer string
	var err error
	if truthy(args["remove"]) {
		answer, err = lessons.RemoveLesson(key)
	} else {
		answer, err = lessons.SaveLesson(workspace, key, argText(args, "topic"), argText(args, "text"))
	}
	if err != nil {
		return "Error: " + err.Error()
	}
	if strings.HasPrefix(answer, "Lesson ") {
		announce(event, "save_lesson", args)
	}
	return answer
}

// ReportAPIBug is the report_api_bug tool: the tool event first, then
// issues.Report with the model label of `cfg`; `opt` carries the workspace
// and the origin ("" = developer mode; evals name the task).
func ReportAPIBug(args map[string]any, cfg config.Config, opt issues.Options, event func(string)) string {
	announce(event, "report_api_bug", args)
	answer, err := issues.Report(cfg, issues.ModelLabel(cfg), argText(args, "title"), argText(args, "description"), opt)
	if err != nil {
		return "Error: " + err.Error()
	}
	return answer
}

// JupyterJobs is the jupyter_jobs tool; `info` is jobs.Jobs.Info for the
// conversation, e.g. `func() string { return registry.Info(id) }`. The event
// comes after the call, as in Python.
func JupyterJobs(args map[string]any, info func() string, event func(string)) string {
	answer := info()
	announce(event, "jupyter_jobs", args)
	return answer
}

// Execution is one card the app must show: execute_python/execute_jupyter/
// start_jupyter_job (target chemotion/jupyter/job), an MCP tool call (mcp), or
// an MCP admin call (mcp-add/mcp-remove). The Executor answers with the text
// for the model.
type Execution struct {
	Purpose string
	Code    string
	Target  string
	// Tool is the MCP tool's agent name for target "mcp", else "".
	Tool string
}

// ExecuteTarget maps a code tool to its card target; the JupyterLab
// ones exist only with `jupyter`.
func ExecuteTarget(name string, jupyter bool) (string, bool) {
	switch {
	case name == "execute_python":
		return "chemotion", true
	case jupyter && name == "execute_jupyter":
		return "jupyter", true
	case jupyter && name == "start_jupyter_job":
		return "job", true
	}
	return "", false
}

// NoCodeText is the answer to a code tool without code.
const NoCodeText = "No code given."

// ExecuteCall prepares an execute_python/execute_jupyter/start_jupyter_job
// call. ok is false when the name is none of them (for this `jupyter` flag);
// answer is non-empty (NoCodeText) when no card must be shown.
func ExecuteCall(name string, args map[string]any, jupyter bool) (call Execution, answer string, ok bool) {
	target, ok := ExecuteTarget(name, jupyter)
	if !ok {
		return Execution{}, "", false
	}
	code := argText(args, "code")
	if strings.TrimFunc(code, pyIsSpace) == "" {
		return Execution{}, NoCodeText, true
	}
	return Execution{Purpose: argText(args, "purpose"), Code: code, Target: target}, "", true
}

// RunOutcome is the lesson bookkeeping of one answered execute_* call:
// `failedRun` (per conversation, reset by the user's next message) is set by
// an answer containing FailedText; the first answer with RanText after that
// gets LessonReminder (not headless) and clears it. Returns the answer to give.
func RunOutcome(answer string, failedRun *bool, headless bool) string {
	switch {
	case strings.Contains(answer, FailedText):
		*failedRun = true
	case strings.Contains(answer, RanText) && *failedRun:
		*failedRun = false
		if !headless {
			answer += "\n\n" + LessonReminder
		}
	}
	return answer
}

// MCPToolCall is a call of an MCP server's tool (name `mcp__<server>__<tool>`
// that the hub has): the card shows the arguments as indented JSON.
func MCPToolCall(name, rawArgs string, args map[string]any) Execution {
	return Execution{Purpose: ToolSummary(name, args), Code: IndentJSON(rawArgs), Target: "mcp", Tool: name}
}

// MCPAdminCall is add_mcp_server (card code = the settings entry as JSON, from
// the raw arguments) or remove_mcp_server (`{"name": "..."}`, ASCII-escaped
// like Python's json.dumps). ok is false for other names.
func MCPAdminCall(name, rawArgs string, args map[string]any) (Execution, bool) {
	switch name {
	case "add_mcp_server":
		return Execution{Purpose: ToolSummary(name, args), Code: MCPServerEntryJSON(rawArgs), Target: "mcp-add"}, true
	case "remove_mcp_server":
		return Execution{Purpose: ToolSummary(name, args), Code: `{"name": ` + asciiJSONString(argText(args, "name")) + `}`, Target: "mcp-remove"}, true
	}
	return Execution{}, false
}

// asciiJSONString is json.dumps(s) (ensure_ascii=True).
func asciiJSONString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < 0x20 || (r >= 0x7f && r < 0x10000):
			fmt.Fprintf(&b, `\u%04x`, r)
		case r >= 0x10000:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// MCPAdminHint is added to the unknown-tool answer of an MCP admin tool outside a /mcp turn.
const MCPAdminHint = " MCP servers can only be added or removed in a turn whose message starts with /mcp; tell the " +
	"user to write one."

// UnknownTool is the answer to a tool that does not exist (or is not offered)
// in this turn; `names` are the names of the current tools in order.
func UnknownTool(name string, names []string) string {
	hint := ""
	if IsMCPAdminTool(name) {
		hint = MCPAdminHint
	}
	return fmt.Sprintf("There is no tool %s. Use one of: %s.%s", name, strings.Join(names, ", "), hint)
}

// DidYouMean is the offered tool name closest to name, or "" when none is close (G20): a bare
// chemotion tool name finds its chemotion_ tool, else a prefix or small edit-distance match.
func DidYouMean(name string, names []string) string {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxEditLen {
		return ""
	}
	for _, n := range names {
		if n == name {
			return ""
		}
	}
	for _, n := range names {
		if n == ChemotionPrefix+name {
			return n
		}
	}
	lower := strings.ToLower(name)
	best, bestDist := "", 1<<30
	limit := len(name) / 4
	if limit < 2 {
		limit = 2
	}
	for _, n := range names {
		ln := strings.ToLower(n)
		d := min(editDistance(lower, ln), editDistance(lower, strings.TrimPrefix(ln, ChemotionPrefix)))
		if len(lower) >= 4 && (strings.HasPrefix(ln, lower) || strings.HasPrefix(lower, ln) ||
			strings.HasPrefix(ln, ChemotionPrefix+lower)) {
			d = 0
		}
		if d < bestDist && d <= limit {
			best, bestDist = n, d
		}
	}
	return best
}

// maxEditLen bounds editDistance's input: tool names are at most 64 characters, and a longer
// name from the model must not cost quadratic time or a large allocation.
const maxEditLen = 256

func editDistance(a, b string) int {
	if len(a) > maxEditLen || len(b) > maxEditLen {
		return max(len(a), len(b))
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
