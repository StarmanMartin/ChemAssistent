// Package mcp is the MCP client of the agents (port of mcp_client.py): the
// servers the user added in the settings (or the agent adds in a "/mcp" turn)
// and the per-conversation Hub that starts them, names their tools
// mcp__<server>__<tool> and ends them with the conversation. The protocol
// itself (initialize, tools/list, tools/call, cancellation, both transports)
// is the official go-sdk's client; this package adds what the app needs
// around it: program lookup and process-tree handling for stdio servers,
// header injection and error texts for Streamable HTTP, the tool naming and
// the outcomes the result panel shows.
//
// Transports: stdio (a program: `npx -y <package>`, `uvx <package>`,
// `docker run -i --rm <image>`, ...) and Streamable HTTP (a URL). The old
// HTTP+SSE transport and OAuth are not supported (a token goes into headers).
// os/exec is used here (stdio servers), in cliagent and (exec.LookPath) in progs.
package mcp

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Constants of mcp_client.py.
const (
	// ProtocolVersion is what the client asks for (the server may answer an
	// older supported one).
	ProtocolVersion = "2025-06-18"
	// MaxDescriptionChars is what a tool's description may add to every request.
	MaxDescriptionChars = 1500
	// StderrLines are kept of a stdio server's stderr for error messages.
	StderrLines = 30
	// MaxToolName is the limit of the OpenAI API's tool names.
	MaxToolName = 64
	// ToolPrefix starts the agent's names of MCP tools (tools.MCPToolPrefix).
	ToolPrefix = "mcp__"
	// MaxToolPages bounds the tools/list pagination.
	MaxToolPages = 50
)

// Error is a problem with a server, with a text for the user (McpError).
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errorf(msg string) error { return &Error{Msg: msg} }

var badToolChars = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// ToolName is the agent's name of a server's tool.
func ToolName(server, tool string) string {
	name := ToolPrefix + server + "__" + badToolChars.ReplaceAllString(tool, "_")
	if len(name) > MaxToolName { // all ASCII: server names are, the tool is sanitized
		name = name[:MaxToolName]
	}
	return name
}

// SplitToolName is (server, tool) of ToolName; server names have no "__".
func SplitToolName(name string) (server, tool string) {
	server, tool, _ = strings.Cut(strings.TrimPrefix(name, ToolPrefix), "__")
	return server, tool
}

// clipRunes cuts s to n characters (Python's s[:n]).
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

var errNotRunning = errors.New("not running")
