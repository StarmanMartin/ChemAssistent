package cliagent

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Constants of cli_agent.py.
const (
	// Server is the bridge's MCP server name: Claude calls its tools mcp__chemotion__<tool>.
	Server = "chemotion"
	// ToolTimeoutS: execute_python waits for the user; the CLIs' MCP timeouts must not end it.
	ToolTimeoutS = 86400
	// StartupTimeoutS: the bridge's tools/list waits for the user's MCP servers (npx may download).
	StartupTimeoutS = 300
	// StderrLines are kept for the error text.
	StderrLines = 40
	// MaxContextChars: an earlier conversation the CLI has no session for goes in as a transcript.
	MaxContextChars = 30000
	// ContextNote starts that transcript.
	ContextNote = "(Continued conversation. What was said before, for context; earlier tool calls and " +
		"results are not included:)\n"
)

// CodexDisabledFeatures are the Codex features that give the model tools of
// its own (unknown names are ignored by older and newer versions; the
// read-only sandbox is the second fence).
var CodexDisabledFeatures = []string{"shell_tool", "unified_exec", "apps", "browser_use", "browser_use_external",
	"computer_use", "in_app_browser", "image_generation", "view_image"}

// readTools are the bridge's read-only tools (shown as "tool" events).
var readTools = []string{"read_file", "grep", "list_files", "view_page"}

// Options configure a CliAgent.
type Options struct {
	// Config says which CLI (Agent "claude"/"codex"), its AgentCommand and AIModel
	// ("" = the CLI's default), DeveloperMode and HistoryAccess.
	Config       config.Config
	SystemPrompt string
	// OnEvent receives the events of agent.Agent: text, thinking, tool, done,
	// error, stopped.
	OnEvent func(kind string, data any)
	AutoRun string
	// Address and Token are the app's ipc endpoint (ipc.Server.Address/Token);
	// the bridge's calls go there.
	Address, Token string
	// SessionToken ties the bridge's calls to this conversation ("" = random).
	SessionToken string
	// Workspace is the CLI's working directory and the file tools' workspace
	// ("" = paths.WorkspaceDir()); StateDir holds the per-turn temp dirs
	// ("" = paths.StateDir()); HistoryDir is read with HistoryAccess
	// ("" = paths.HistoryDir()); SkillsDir is passed on to the bridge.
	Workspace, StateDir, HistoryDir, SkillsDir string
	// Vision false leaves view_page out of the bridge; nil = true.
	Vision *bool
	// Bridge is the command line that starts the bridge, the session file's
	// path is appended ("" = this program with "mcp-bridge").
	Bridge []string
	// Env is added to the CLI's environment (tests).
	Env []string
}

// CliAgent is one conversation with a CLI agent.
type CliAgent struct {
	opts Options

	mu           sync.Mutex
	config       config.Config
	messages     []agent.Message
	roots        []string
	attachments  []string
	autoRun      string
	vision       *bool
	session      string // the CLI's own session id (claude session_id, codex thread_id)
	sessionToken string
	mcpAdmin     bool
	prompt       string // the message of the current turn, for Retry
	context      string // Restore without a session: the earlier conversation as text
	busy         bool
	process      *exec.Cmd

	cancelled atomic.Bool

	// The turn in progress (only the turn's goroutine touches these).
	parts     []string
	streamed  map[string]bool
	message   string
	result    *outcome
	lastError string
}

type outcome struct {
	ok    bool
	error string
}

// New starts a conversation with the system prompt as its first message.
func New(o Options) *CliAgent {
	a := &CliAgent{opts: o, config: o.Config, vision: o.Vision, sessionToken: o.SessionToken}
	a.autoRun = validMode(o.AutoRun)
	if a.sessionToken == "" {
		a.sessionToken = randomToken()
	}
	a.messages = []agent.Message{{"role": "system", "content": o.SystemPrompt}}
	historyDir := o.HistoryDir
	if historyDir == "" {
		historyDir = paths.HistoryDir()
	}
	a.roots = tools.BaseRoots(o.Config.HistoryAccess, a.workspace(), historyDir)
	return a
}

func (a *CliAgent) workspace() string {
	if a.opts.Workspace != "" {
		return a.opts.Workspace
	}
	return paths.WorkspaceDir()
}

func validMode(mode string) string {
	if slices.Contains(config.AutoRunModes, mode) {
		return mode
	}
	return "off"
}

func (a *CliAgent) emit(kind string, data any) {
	if a.opts.OnEvent != nil {
		a.opts.OnEvent(kind, data)
	}
}

// ---- the agent.Agent interface -------------------------------------------------

// SessionToken is what the app's execute handler checks (ipc "session").
func (a *CliAgent) SessionToken() string { return a.sessionToken }

// MCPAdmin says whether the current turn is a "/mcp" turn: only then may the bridge add or remove MCP
// servers (app.execute_for_bridge).
func (a *CliAgent) MCPAdmin() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mcpAdmin
}

// Session is the CLI's own session id (saved with the conversation; it
// resumes only with the same CLI).
func (a *CliAgent) Session() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.session
}

// SetAutoRun: the next turn's bridge describes execute_python for `mode`; the
// app decides about every call with its current mode anyway.
func (a *CliAgent) SetAutoRun(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.autoRun = validMode(mode)
}

// SetModel switches the model for the next turn ("" = the CLI's default).
func (a *CliAgent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.config.AIModel = model
}

// Model is the current model.
func (a *CliAgent) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.AIModel
}

// SetVision tells whether the model takes images (view_page is offered unless false).
func (a *CliAgent) SetVision(vision *bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.vision = vision
}

// Vision is what is known about image support (nil = unknown).
func (a *CliAgent) Vision() *bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.vision
}

// Messages is a copy of the message list (plain user and assistant texts).
func (a *CliAgent) Messages() []agent.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]agent.Message, len(a.messages))
	for i, m := range a.messages {
		c := make(agent.Message, len(m))
		for k, v := range m {
			c[k] = v
		}
		out[i] = c
	}
	return out
}

// Usage: a CLI agent reports no token usage.
func (a *CliAgent) Usage() []agent.UsageEntry { return nil }

// CurrentCallID: a CLI agent's tool calls are not recorded as training data.
func (a *CliAgent) CurrentCallID() string { return "" }

// ToolDefinitions: the CLI has its tools from the bridge, not from the app.
func (a *CliAgent) ToolDefinitions() []tools.Tool { return nil }

// Busy reports whether a turn is running.
func (a *CliAgent) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

// Roots are what the bridge's file tools may read.
func (a *CliAgent) Roots() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.roots)
}

// Attachments are the files and folders the user attached (a part of Roots).
func (a *CliAgent) Attachments() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.attachments)
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

// attach makes a file or folder readable from now on (a.mu held).
func (a *CliAgent) attach(path string) {
	if !slices.Contains(a.roots, path) {
		a.roots = append(a.roots, path)
		a.attachments = append(a.attachments, path)
	}
}

// Restore continues a saved conversation: its messages behind the current
// system prompt and the attachments that still exist. `session` is the CLI
// session it had (only when it was this CLI's); without one, the CLI gets the
// earlier messages as text with the next message.
func (a *CliAgent) Restore(messages []agent.Message, roots []string, session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.messages = a.messages[:1:1]
	for _, m := range messages {
		if m != nil && m["role"] != "system" {
			a.messages = append(a.messages, m)
		}
	}
	for _, item := range roots {
		if _, err := os.Stat(item); err == nil {
			a.attach(resolvePath(item))
		}
	}
	a.session = session
	a.context = ""
	if session != "" {
		return
	}
	var lines []string
	for _, m := range a.messages[1:] {
		content := agent.MessageText(m["content"])
		if strings.HasPrefix(content, agent.ImagesNote) {
			continue // the built-in agent's view_page images
		}
		role, _ := m["role"].(string)
		if (role == "user" || role == "assistant") && strings.TrimSpace(content) != "" {
			lines = append(lines, strings.ToUpper(role[:1])+role[1:]+": "+strings.TrimSpace(content))
		}
	}
	text := strings.Join(lines, "\n\n")
	if r := []rune(text); len(r) > MaxContextChars {
		text = string(r[len(r)-MaxContextChars:])
	}
	a.context = text
}

// Cancel ends the running turn: the CLI is killed as a process tree (with
// the bridge it started). Safe from any goroutine; never blocks.
func (a *CliAgent) Cancel() {
	a.cancelled.Store(true)
	a.mu.Lock()
	cmd := a.process
	a.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		go killTree(cmd.Process.Pid)
	}
}

// Cancelled reports whether Cancel was called since the turn began.
func (a *CliAgent) Cancelled() bool { return a.cancelled.Load() }

// Send adds the user's message (with the attachments' note) and runs the turn
// in the caller's goroutine.
func (a *CliAgent) Send(text string, attachments []string) { a.send(text, attachments, false) }

// SendMCPAdmin is Send for a "/mcp" message: the bridge offers the MCP admin tools.
func (a *CliAgent) SendMCPAdmin(text string, attachments []string) { a.send(text, attachments, true) }

func (a *CliAgent) send(text string, attachments []string, mcpAdmin bool) {
	a.mu.Lock()
	a.busy = true
	a.cancelled.Store(false)
	a.mcpAdmin = mcpAdmin
	var lines []string
	for _, item := range attachments {
		path := resolvePath(item)
		if _, err := os.Stat(path); err == nil {
			a.attach(path)
			lines = append(lines, tools.DescribeAttachment(path))
		}
	}
	if len(lines) > 0 {
		text += tools.AttachmentNote + strings.Join(lines, "\n")
	}
	a.messages = append(a.messages, agent.Message{"role": "user", "content": text})
	a.prompt = text
	a.mu.Unlock()
	a.run()
}

// Retry runs the last message again (the CLI may already have part of it in its session).
func (a *CliAgent) Retry() {
	a.mu.Lock()
	a.busy = true
	a.cancelled.Store(false)
	a.mu.Unlock()
	a.run()
}

// ---- one turn ----------------------------------------------------------------------

// tail keeps the last StderrLines lines written to it.
type tail struct {
	mu    sync.Mutex
	lines []string
	part  string
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.part += string(p)
	for {
		i := strings.IndexByte(t.part, '\n')
		if i < 0 {
			break
		}
		t.lines = append(t.lines, t.part[:i])
		t.part = t.part[i+1:]
		if len(t.lines) > StderrLines {
			t.lines = t.lines[1:]
		}
	}
	return len(p), nil
}

func (t *tail) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := t.lines
	if t.part != "" {
		lines = append(slices.Clone(lines), t.part)
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if r := []rune(text); len(r) > 2000 {
		text = string(r[len(r)-2000:])
	}
	return text
}

func (a *CliAgent) run() {
	a.parts, a.streamed, a.message, a.result, a.lastError = nil, map[string]bool{}, "", nil, ""
	defer func() {
		a.mu.Lock()
		a.process = nil
		a.busy = false
		a.mu.Unlock()
	}()
	err := a.turn()
	switch {
	case err == nil:
		a.emit("done", nil)
	case a.cancelled.Load():
		a.emit("stopped", nil)
	default:
		a.emit("error", err.Error())
	}
}

// turn runs the CLI once. A nil error is a finished answer; a cancelled turn
// returns an error and run() reports "stopped".
func (a *CliAgent) turn() error {
	a.mu.Lock()
	cfg := a.config
	a.mu.Unlock()
	label := config.AgentLabels[cfg.Agent]
	program := FindCommand(cfg.AgentCommand)
	if program == "" {
		if problem := CommandProblem(cfg); problem != "" {
			return errors.New(problem)
		}
		return errors.New("The CLI was not found.")
	}
	stateDir := a.opts.StateDir
	if stateDir == "" {
		stateDir = paths.StateDir()
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	folder, err := os.MkdirTemp(stateDir, "cli-") // mode 0700
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)

	args, err := a.command(cfg, program, folder)
	if err != nil {
		return err
	}
	a.mu.Lock()
	prompt, context, session := a.prompt, a.context, a.session
	a.mu.Unlock()
	if context != "" {
		prompt = ContextNote + context + "\n\n---\n\n" + prompt
	}
	if cfg.Agent == "codex" && session == "" && instructionsInPrompt(program) {
		prompt = a.opts.SystemPrompt + "\n\n---\n\n" + prompt
	}

	if info, err := os.Stat(a.workspace()); err != nil || !info.IsDir() {
		return fmt.Errorf("The workspace folder %s is missing; reinstall the app.", a.workspace())
	}
	cmd := progs.Command(program, args...)
	cmd.Dir = a.workspace()
	cmd.Env = append(ChildEnv(program),
		"MCP_TOOL_TIMEOUT="+strconv.Itoa(ToolTimeoutS*1000), // claude, in ms
		"MCP_TIMEOUT="+strconv.Itoa(StartupTimeoutS*1000))   // claude's server start, in ms
	cmd.Env = append(cmd.Env, a.opts.Env...)
	cmd.Stdin = strings.NewReader(prompt)
	stderr := &tail{}
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	ownGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	a.mu.Lock()
	if a.cancelled.Load() { // Cancel before the start
		a.mu.Unlock()
		return errors.New("cancelled")
	}
	if err := cmd.Start(); err != nil {
		a.mu.Unlock()
		return fmt.Errorf("Cannot start %s: %v", program, err)
	}
	a.process = cmd
	a.mu.Unlock()

	reader := bufio.NewReaderSize(stdout, 1<<16)
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var event map[string]any
			if json.Unmarshal(line, &event) == nil && event != nil {
				a.handle(cfg.Agent, event)
			}
		}
		if rerr != nil {
			break
		}
	}
	_ = cmd.Wait()

	var answerParts []string
	for _, p := range a.parts {
		if p = strings.TrimSpace(p); p != "" {
			answerParts = append(answerParts, p)
		}
	}
	if answer := strings.Join(answerParts, "\n\n"); answer != "" {
		a.mu.Lock()
		a.messages = append(a.messages, agent.Message{"role": "assistant", "content": answer})
		a.mu.Unlock()
	}
	if a.cancelled.Load() {
		return errors.New("cancelled")
	}
	if a.result == nil || !a.result.ok {
		detail := ""
		if a.result != nil {
			detail = a.result.error
		}
		if detail == "" {
			detail = a.lastError
		}
		if detail == "" {
			detail = stderr.text()
		}
		msg := fmt.Sprintf("%s ended with exit code %d", label, cmd.ProcessState.ExitCode())
		if detail != "" {
			return errors.New(msg + ": " + detail)
		}
		return errors.New(msg + ".")
	}
	a.mu.Lock()
	a.context = "" // the CLI has it in its session now
	a.mu.Unlock()
	return nil
}

// instructionsInPrompt: a .cmd shim (npm on Windows) goes through cmd.exe,
// whose 8191 character limit the instructions as an argument could break.
func instructionsInPrompt(program string) bool {
	return goos == "windows" && progs.IsBatch(program)
}

// goos is runtime.GOOS (tests switch the platform).
var goos = runtime.GOOS

// bridge writes the session file and returns the bridge's command line.
func (a *CliAgent) bridge(cfg config.Config, folder string) ([]string, error) {
	a.mu.Lock()
	s := SessionFile{
		Address: a.opts.Address, Token: a.opts.Token, Session: a.sessionToken, AutoRun: a.autoRun,
		Roots: slices.Clone(a.roots), Developer: cfg.DeveloperMode, Model: issues.ModelLabel(cfg),
		MCPAdmin: a.mcpAdmin, Workspace: a.workspace(), SkillsDir: a.opts.SkillsDir,
		HistoryAccess: cfg.HistoryAccess,
	}
	if a.vision != nil && !*a.vision {
		f := false
		s.Vision = &f
	}
	a.mu.Unlock()
	file := filepath.Join(folder, "session.json")
	if err := WriteSession(file, s); err != nil {
		return nil, err
	}
	command := slices.Clone(a.opts.Bridge)
	if len(command) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		command = []string{exe, "mcp-bridge"}
	}
	return append(command, file), nil
}

func toml(value any) string {
	data, _ := json.Marshal(value) // JSON strings are valid TOML
	return string(data)
}

// command is the CLI's argument list (without the program).
func (a *CliAgent) command(cfg config.Config, program, folder string) ([]string, error) {
	bridge, err := a.bridge(cfg, folder)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	session := a.session
	a.mu.Unlock()
	model := cfg.AIModel
	if cfg.Agent == "claude" {
		mcpFile := filepath.Join(folder, "mcp.json")
		if err := config.WritePrivateJSON(mcpFile, map[string]any{"mcpServers": map[string]any{Server: map[string]any{
			"type": "stdio", "command": bridge[0], "args": bridge[1:]}}}); err != nil {
			return nil, err
		}
		promptFile := filepath.Join(folder, "system-prompt.md")
		if err := os.WriteFile(promptFile, []byte(a.opts.SystemPrompt), 0o600); err != nil {
			return nil, err
		}
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages",
			"--system-prompt-file", promptFile,
			"--strict-mcp-config", "--mcp-config", mcpFile,
			// No built-in tools; the bridge's tools need no prompt, anything else is denied.
			"--tools", "", "--allowedTools", "mcp__" + Server, "--permission-mode", "dontAsk"}
		if model != "" {
			args = append(args, "--model", model)
		}
		if session != "" {
			args = append(args, "--resume", session)
		}
		return args, nil
	}
	// codex
	type override struct{ key, value string }
	prefix := "mcp_servers." + Server + "."
	list := []override{
		{"sandbox_mode", toml("read-only")},
		{"approval_policy", toml("never")},
		{"web_search", toml("disabled")},
		{prefix + "command", toml(bridge[0])},
		{prefix + "args", toml(bridge[1:])},
		{prefix + "default_tools_approval_mode", toml("approve")},
		{prefix + "tool_timeout_sec", strconv.Itoa(ToolTimeoutS)},
		{prefix + "startup_timeout_sec", strconv.Itoa(StartupTimeoutS)},
	}
	for _, feature := range CodexDisabledFeatures {
		list = append(list, override{"features." + feature, "false"})
	}
	if !instructionsInPrompt(program) {
		list = append(list, override{"developer_instructions", toml(a.opts.SystemPrompt)})
	}
	args := []string{"exec"}
	if session != "" {
		args = append(args, "resume")
	}
	args = append(args, "--json", "--skip-git-repo-check")
	for _, o := range list {
		args = append(args, "-c", o.key+"="+o.value)
	}
	if model != "" {
		args = append(args, "-m", model)
	}
	if session != "" {
		args = append(args, session)
	}
	return append(args, "-"), nil
}

// ---- events --------------------------------------------------------------------------

func (a *CliAgent) text(text string) {
	if len(a.parts) == 0 {
		a.parts = append(a.parts, "")
	}
	a.parts[len(a.parts)-1] += text
	a.emit("text", text)
}

// tool handles a tool call: the answer text after it is a new part (a new chat bubble).
func (a *CliAgent) tool(name string, arguments any) {
	a.parts = append(a.parts, "")
	name = strings.TrimPrefix(name, "mcp__"+Server+"__")
	args, _ := arguments.(map[string]any)
	if s, ok := arguments.(string); ok {
		_ = json.Unmarshal([]byte(s), &args)
	}
	if args == nil {
		args = map[string]any{}
	}
	switch {
	case slices.Contains(readTools, name) || name == "report_api_bug" || name == "list_mcp_servers":
		a.emit("tool", tools.ToolSummary(name, args))
	case name != "execute_python" && !strings.Contains(name, "__") && !tools.IsMCPAdminTool(name):
		// execute_python, the MCP servers' tools (server__tool) and add/remove show their cards.
		a.emit("tool", "Used "+name)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func (a *CliAgent) setSession(id string) {
	a.mu.Lock()
	a.session = id
	a.mu.Unlock()
}

func (a *CliAgent) handle(kind string, event map[string]any) {
	if kind == "claude" {
		a.handleClaude(event)
	} else {
		a.handleCodex(event)
	}
}

func (a *CliAgent) handleClaude(event map[string]any) {
	if id := str(event["session_id"]); id != "" {
		a.setSession(id)
	}
	switch str(event["type"]) {
	case "stream_event":
		inner := obj(event["event"])
		switch str(inner["type"]) {
		case "message_start":
			a.message = str(obj(inner["message"])["id"])
		case "content_block_start":
			if str(obj(inner["content_block"])["type"]) == "thinking" {
				a.emit("thinking", nil)
			}
		case "content_block_delta":
			delta := obj(inner["delta"])
			if str(delta["type"]) == "text_delta" && str(delta["text"]) != "" {
				a.streamed[a.message] = true
				a.text(str(delta["text"]))
			}
		}
	case "assistant":
		message := obj(event["message"])
		blocks, _ := message["content"].([]any)
		for _, b := range blocks {
			block := obj(b)
			switch {
			case str(block["type"]) == "text" && str(block["text"]) != "" && !a.streamed[str(message["id"])]:
				a.text(str(block["text"])) // no partial messages from this CLI version
			case str(block["type"]) == "tool_use":
				a.tool(str(block["name"]), block["input"])
			}
		}
	case "result":
		isError, _ := event["is_error"].(bool)
		if !isError && str(event["subtype"]) == "success" {
			a.result = &outcome{ok: true}
			return
		}
		detail := str(event["result"])
		if detail == "" {
			if errs, ok := event["errors"].([]any); ok {
				var parts []string
				for _, e := range errs {
					parts = append(parts, fmt.Sprint(e))
				}
				detail = strings.Join(parts, ", ")
			}
		}
		if detail == "" {
			detail = str(event["subtype"])
		}
		a.result = &outcome{error: detail}
	}
}

func (a *CliAgent) handleCodex(event map[string]any) {
	item := obj(event["item"])
	switch str(event["type"]) {
	case "thread.started":
		if id := str(event["thread_id"]); id != "" {
			a.setSession(id)
		}
	case "item.started":
		if str(item["type"]) == "reasoning" {
			a.emit("thinking", nil)
		}
	case "item.completed":
		switch typ := str(item["type"]); {
		case typ == "agent_message" && str(item["text"]) != "":
			if len(a.parts) > 0 && strings.TrimSpace(a.parts[len(a.parts)-1]) != "" {
				a.text("\n\n")
			}
			a.text(str(item["text"]))
		case typ == "mcp_tool_call":
			a.tool(str(item["tool"]), item["arguments"])
		case typ != "reasoning" && typ != "error" && typ != "todo_list": // errors there are warnings
			if typ == "" {
				typ = "a tool"
			}
			a.tool(typ, map[string]any{})
		}
	case "error":
		if m := str(event["message"]); m != "" {
			a.lastError = m // also "Reconnecting...": only shown if the turn fails
		}
	case "turn.failed":
		message := str(obj(event["error"])["message"])
		if message == "" {
			message = a.lastError
		}
		var body struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(message), &body) == nil && body.Error.Message != "" { // often the API's JSON error body
			message = body.Error.Message
		}
		a.result = &outcome{error: message}
	case "turn.completed":
		a.result = &outcome{ok: true}
	}
}

func randomToken() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
