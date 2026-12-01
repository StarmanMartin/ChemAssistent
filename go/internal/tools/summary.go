package tools

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// Clip is agent.clip(text) with the default limit MaxAnswerChars.
func Clip(text string) string { return ClipTo(text, MaxAnswerChars) }

// ClipTo is clip(text, limit): characters, not bytes.
func ClipTo(text string, limit int) string {
	n := runeCount(text)
	if n <= limit {
		return text
	}
	return runePrefix(text, limit) + fmt.Sprintf("\n... (%d more characters not shown)", n-limit)
}

// MCPCommand reports whether the user's message asks to manage MCP servers
// ("/mcp ..."): that turn gets MCPAdminTools. agent.MCP_COMMAND is the
// regular expression `\s*/mcp(?![\w-])` (ignore case), matched at the start.
func MCPCommand(text string) bool {
	rest := strings.TrimLeftFunc(text, pyIsSpace)
	if len(rest) < 4 || !strings.EqualFold(rest[:4], "/mcp") {
		return false
	}
	for _, c := range rest[4:] {
		return !(unicode.IsLetter(c) || unicode.IsNumber(c) || c == '_' || c == '-')
	}
	return true
}

// ToolSummary is the note the chat shows for a tool call (agent.tool_summary).
// arguments are the decoded JSON arguments (json.Number or float64 for numbers).
func ToolSummary(name string, arguments map[string]any) string {
	arg := func(key string) any { return arguments[key] }
	switch name {
	case "read_file":
		return "Read " + pyfmt.Str(arg("path"))
	case "grep":
		where := ""
		if truthy(arg("path")) {
			where = " in " + pyfmt.Str(arg("path"))
		}
		return "Searched “" + pyfmt.Str(arg("pattern")) + "”" + where
	case "view_page":
		part := ""
		if region := arg("region"); truthy(region) && pyfmt.Str(region) != "full" {
			part = " (" + pyfmt.Str(region) + ")"
		}
		page := ""
		if truthy(arg("page")) {
			page = "page " + pyfmt.Str(arg("page")) + " of "
		}
		file := ""
		if truthy(arg("path")) {
			file = pyfmt.Str(arg("path"))
		}
		return "Looked at " + page + pathName(file) + part
	case "jupyter_jobs":
		return "Checked the background jobs"
	case "save_lesson":
		verb := "Saved"
		if truthy(arg("remove")) {
			verb = "Removed"
		}
		return verb + " a lesson: " + pyfmt.Str(arg("key"))
	case "report_api_bug":
		return "Reported a chemotion_api bug: " + pyfmt.Str(arg("title"))
	case "list_mcp_servers":
		return "Listed the MCP servers"
	case "add_mcp_server", "remove_mcp_server":
		verb := "Remove"
		if name == "add_mcp_server" {
			verb = "Add"
		}
		return verb + " the MCP server " + pyfmt.Str(arg("name"))
	}
	if strings.HasPrefix(name, MCPToolPrefix) {
		server, tool, _ := strings.Cut(strings.TrimPrefix(name, MCPToolPrefix), "__")
		return "MCP " + server + " · " + tool
	}
	where := "the workspace"
	if truthy(arg("path")) {
		where = pyfmt.Str(arg("path"))
	}
	return "Listed " + where
}
