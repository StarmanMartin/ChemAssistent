package main

// The bridge: `chem-assistent mcp-bridge <session file>` (mcp_bridge.py). The
// stdio MCP server the CLI agents (Claude Code, Codex) start. It offers the
// built-in agent's tools without JupyterLab — execute_python, the read-only
// file tools, view_page (an MCP image block; left out with `vision: false`),
// save_lesson and, in developer mode, report_api_bug — and nothing else (the
// CLIs' own tools are switched off, cliagent). execute_python goes over ipc to
// the running app as an "execute" request: the app shows a card in the result
// panel (auto-run included) and answers once the user ran or rejected the code.
//
// The MCP servers the user added run in the app: tools/list asks it for their
// tools ({"type": "mcp_tools"}), offered as <server>__<tool> (the CLI adds its
// own mcp__chemotion__ prefix), and a call goes to the app as an "execute"
// with target "mcp". In a "/mcp" turn (mcp_admin in the session file) the
// bridge also offers list_mcp_servers ({"type": "mcp_list"}) and
// add/remove_mcp_server (targets "mcp-add"/"mcp-remove", confirmed on a card).
//
// The session file (written by cliagent for every turn, mode 0600) is
// cliagent.SessionFile. The bridge speaks MCP with the official go-sdk server
// over stdin/stdout; nothing else may be written to stdout.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/StarmanMartin/ChemAssistent/go/internal/cliagent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

const (
	bridgeServerName = "chemotion"
	bridgeVersion    = "1"
	// maxResponseBytes is mcp_bridge.MAX_RESPONSE_BYTES.
	maxResponseBytes = 4_000_000
	bridgeUsage      = "usage: chem-assistent mcp-bridge <session file>   (or --session-file <session file>)"
)

// runMCPBridge is the `mcp-bridge` subcommand: args are what follows it on the
// command line. It returns the process's exit code.
func runMCPBridge(args []string) int {
	return runBridge(args, &sdk.StdioTransport{})
}

func runBridge(args []string, transport sdk.Transport) int {
	var file string
	switch {
	case len(args) == 1:
		file = args[0]
	case len(args) == 2 && args[0] == "--session-file":
		file = args[1]
	default:
		fmt.Fprintln(os.Stderr, bridgeUsage)
		return 2
	}
	session, err := cliagent.ReadSession(file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-bridge: cannot read the session file: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := newBridge(session).server().Run(ctx, transport); err != nil && ctx.Err() == nil &&
		!errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "mcp-bridge: %v\n", err)
		return 1
	}
	return 0
}

type bridge struct {
	s         cliagent.SessionFile
	sandbox   *tools.Sandbox
	workspace string
	vision    bool
	tools     []tools.Tool
}

func newBridge(s cliagent.SessionFile) *bridge {
	b := &bridge{s: s, vision: s.Vision == nil || *s.Vision}
	b.workspace = s.Workspace
	if b.workspace == "" {
		b.workspace = paths.WorkspaceDir()
	}
	historyDir := ""
	if s.HistoryAccess {
		historyDir = paths.HistoryDir()
	}
	b.sandbox = tools.NewSandbox(b.workspace, s.SkillsDir, s.HistoryAccess, historyDir)
	b.sandbox.Roots = nil // the session's roots are the whole truth (workspace, attachments, ...)
	for _, root := range s.Roots {
		b.sandbox.AddRoot(root)
	}
	// Order as mcp_bridge.py: execute_python, the read-only tools, view_page, save_lesson, report_api_bug.
	b.tools = tools.BuildTools(tools.Options{Mode: s.AutoRun, Developer: s.Developer, Vision: b.vision})
	if s.MCPAdmin {
		b.tools = append(b.tools, tools.MCPAdminTools()...)
	}
	return b
}

// sdkTool is an OpenAI-style tool (tools package) as an MCP tool.
func sdkTool(t tools.Tool, readOnly bool) *sdk.Tool {
	function, _ := t["function"].(map[string]any)
	name, _ := function["name"].(string)
	description, _ := function["description"].(string)
	return &sdk.Tool{Name: name, Description: description, InputSchema: function["parameters"],
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly}}
}

func (b *bridge) server() *sdk.Server {
	server := sdk.NewServer(&sdk.Implementation{Name: bridgeServerName, Version: bridgeVersion}, nil)
	for _, t := range b.tools {
		name := tools.ToolName(t)
		readOnly := name != "execute_python" && name != "save_lesson" && name != "report_api_bug" &&
			!(tools.IsMCPAdminTool(name) && name != "list_mcp_servers")
		server.AddTool(sdkTool(t, readOnly), func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return b.call(ctx, req.Params.Name, req.Params.Arguments), nil
		})
	}
	server.AddReceivingMiddleware(b.middleware)
	return server
}

func (b *bridge) registered(name string) bool {
	for _, t := range b.tools {
		if tools.ToolName(t) == name {
			return true
		}
	}
	return false
}

// middleware adds the app's MCP tools: tools/list asks the app (it may first
// start the servers, which can take a while), and a call of a name that has
// "__" (not one of ours) is forwarded as a card.
func (b *bridge) middleware(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		switch method {
		case "tools/list":
			result, err := next(ctx, method, req)
			if list, ok := result.(*sdk.ListToolsResult); ok && err == nil {
				list.Tools = append(list.Tools, b.appTools(ctx)...)
			}
			return result, err
		case "tools/call":
			// Not one of ours (an app MCP tool, an admin tool outside a /mcp turn, a typo): answered as
			// a tool error with the list of names, not as a protocol error.
			if call, ok := req.(*sdk.CallToolRequest); ok && !b.registered(call.Params.Name) {
				return b.call(ctx, call.Params.Name, call.Params.Arguments), nil
			}
		}
		return next(ctx, method, req)
	}
}

// appTools are the app's MCP tools for this conversation as <server>__<tool>.
func (b *bridge) appTools(ctx context.Context) []*sdk.Tool {
	answer, err := b.ask(ctx, ipc.Request{Type: ipc.TypeMCPTools})
	if err != nil {
		return nil // the CLI goes on with the built-in tools
	}
	var data struct {
		Tools []map[string]any `json:"tools"`
		// G18: the conversation's chemotion_ tools (prefixed names, already MCP tool objects).
		Chemotion []map[string]any `json:"chemotion_tools"`
	}
	if json.Unmarshal(answer, &data) != nil {
		return nil
	}
	var list []*sdk.Tool
	for _, item := range append(append([]map[string]any{}, data.Tools...), data.Chemotion...) {
		name, _ := item["name"].(string)
		if !strings.HasPrefix(name, tools.MCPToolPrefix) && !strings.HasPrefix(name, tools.ChemotionPrefix) {
			continue
		}
		description, _ := item["description"].(string)
		schema := item["inputSchema"]
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		annotations := &sdk.ToolAnnotations{}
		if a, ok := item["annotations"].(map[string]any); ok {
			annotations.ReadOnlyHint, _ = a["readOnlyHint"].(bool)
		}
		list = append(list, &sdk.Tool{Name: strings.TrimPrefix(name, tools.MCPToolPrefix), Description: description,
			InputSchema: schema, Annotations: annotations})
	}
	return list
}

func textResult(text string, isError bool) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: isError}
}

func failure(text string) *sdk.CallToolResult { return textResult("Error: "+text, true) }

// call runs one tool: the text answer (or content blocks, view_page).
func (b *bridge) call(ctx context.Context, name string, raw json.RawMessage) *sdk.CallToolResult {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return failure("The arguments must be a JSON object.")
	}
	str := func(key string) string {
		if s, ok := args[key].(string); ok {
			return s
		}
		return ""
	}
	switch {
	case name == "execute_python":
		code := str("code")
		if strings.TrimSpace(code) == "" {
			return failure(tools.NoCodeText)
		}
		return b.execute(ctx, tools.Execution{Purpose: str("purpose"), Code: code, Target: "chemotion"})
	case name == "read_file" || name == "grep" || name == "list_files" || (name == "view_page" && b.vision):
		answer := b.sandbox.Call(name, args)
		if answer.Failed {
			return textResult(answer.Text, true)
		}
		if answer.Image != nil {
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: strings.Replace(answer.Text, "follows in the next message", "follows", 1)},
				&sdk.ImageContent{Data: answer.Image.Data, MIMEType: answer.Image.Mime},
			}}
		}
		return textResult(answer.Text, false)
	case strings.Contains(name, "__"): // an MCP server's tool; built-in names have no "__"
		return b.execute(ctx, tools.MCPToolCall(tools.MCPToolPrefix+name, string(raw), args))
	case strings.HasPrefix(name, tools.ChemotionPrefix): // G18: the app renders it and shows the card
		result := b.execute(ctx, tools.Execution{Code: string(raw), Target: "chemotion", Tool: name})
		if text, ok := result.Content[0].(*sdk.TextContent); ok && strings.HasPrefix(text.Text, "Error: ") {
			result.IsError = true // a refused render (unknown tool, invalid arguments): nothing ran
		}
		return result
	case b.s.MCPAdmin && name == "list_mcp_servers":
		answer, err := b.ask(ctx, ipc.Request{Type: ipc.TypeMCPList})
		if err != nil {
			return failure(err.Error())
		}
		var data struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(answer, &data)
		return textResult(data.Text, false)
	case b.s.MCPAdmin && (name == "add_mcp_server" || name == "remove_mcp_server"):
		card, _ := tools.MCPAdminCall(name, string(raw), args)
		return b.execute(ctx, card)
	case tools.IsMCPAdminTool(name):
		return failure("MCP servers can only be added or removed in a turn whose message starts with /mcp; " +
			"tell the user to write one.")
	case name == "save_lesson":
		return textResult(tools.SaveLesson(args, b.workspace, nil), false)
	case name == "report_api_bug" && b.s.Developer:
		// Fresh settings (URL, GitHub token); an error while they are incomplete.
		cfg, err := config.LoadConfig(config.Options{})
		if err != nil {
			return failure(err.Error())
		}
		answer, err := issues.Report(cfg, b.s.Model, str("title"), str("description"), issues.Options{Workspace: b.workspace})
		if err != nil {
			return failure(err.Error())
		}
		return textResult(answer, false)
	}
	names := make([]string, 0, len(b.tools))
	for _, t := range b.tools {
		names = append(names, tools.ToolName(t))
	}
	return failure(fmt.Sprintf("There is no tool %s. Use %s.", name, strings.Join(names, ", ")))
}

// execute shows a card in the app (code, an MCP call or an MCP server change).
func (b *bridge) execute(ctx context.Context, card tools.Execution) *sdk.CallToolResult {
	answer, err := b.ask(ctx, ipc.Request{Type: ipc.TypeExecute, Purpose: card.Purpose, Code: card.Code,
		Target: card.Target, Tool: card.Tool})
	if err != nil {
		return failure(err.Error() + " Nothing ran.")
	}
	var data struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(answer, &data) != nil || data.Text == nil {
		return failure("'text' Nothing ran.")
	}
	return textResult(*data.Text, false)
}

// ask is one request to the app (the ipc of the session file's address and
// token) and its one-line JSON answer. The user may take their time, and MCP
// servers may start: no timeout, but ctx (the CLI cancelled the call) or the
// end of the bridge closes the connection, which abandons the card.
func (b *bridge) ask(ctx context.Context, req ipc.Request) (json.RawMessage, error) {
	req.Token, req.Session = b.s.Token, b.s.Session
	network := "unix"
	if runtime.GOOS == "windows" {
		network = "tcp"
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	var d net.Dialer
	conn, err := d.DialContext(dctx, network, b.s.Address)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("ChemAssistent did not answer (%v).", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	line, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return nil, fmt.Errorf("ChemAssistent did not answer (%v).", err)
	}
	data, err := bufio.NewReader(io.LimitReader(conn, maxResponseBytes)).ReadBytes('\n')
	if err != nil && len(data) == 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ChemAssistent did not answer (%v).", err)
	}
	var probe map[string]any
	if json.Unmarshal(data, &probe) != nil || probe == nil {
		return nil, errors.New("ChemAssistent did not answer (not an object).")
	}
	return json.RawMessage(data), nil
}
