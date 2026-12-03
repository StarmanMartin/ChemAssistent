package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/mcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// fakeHub is the conversation's MCP hub: one read-only and one writing tool.
type fakeHub struct {
	mu      sync.Mutex
	calls   []string
	added   []string
	removed []string
	started int
	closed  chan struct{}
	once    sync.Once
}

func newFakeHub() *fakeHub { return &fakeHub{closed: make(chan struct{})} }

func (h *fakeHub) Waiting() bool { return true }
func (h *fakeHub) Start(context.Context) []string {
	h.mu.Lock()
	h.started++
	h.mu.Unlock()
	return []string{"MCP server broken did not start: boom"}
}
func (h *fakeHub) OpenAITools() []map[string]any {
	tool := func(name string) map[string]any {
		return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": "[MCP server fs] x",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}
	}
	return []map[string]any{tool("mcp__fs__read"), tool("mcp__fs__write")}
}
func (h *fakeHub) MCPTools() []map[string]any {
	return []map[string]any{{"name": "mcp__fs__read", "description": "[MCP server fs] x", "inputSchema": map[string]any{"type": "object"},
		"annotations": map[string]any{"readOnlyHint": true}}}
}
func (h *fakeHub) Has(name string) bool      { return strings.HasPrefix(name, "mcp__fs__") }
func (h *fakeHub) ReadOnly(name string) bool { return name == "mcp__fs__read" }
func (h *fakeHub) Describe() string          { return "fs: running" }
func (h *fakeHub) Close()                    { h.once.Do(func() { close(h.closed) }) }
func (h *fakeHub) Remove(name string) mcp.Outcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removed = append(h.removed, name)
	return mcp.Outcome{OK: true, Stdout: "Removed fs."}
}
func (h *fakeHub) Add(_ context.Context, entry string) mcp.Outcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.added = append(h.added, entry)
	return mcp.Outcome{OK: true, Stdout: "Added fs with 2 tools."}
}
func (h *fakeHub) Call(_ context.Context, name, arguments string, timeout time.Duration) mcp.Outcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, name+" "+arguments+" "+timeout.String())
	return mcp.Outcome{OK: true, Stdout: "file text", Result: json.RawMessage(`{"n":1}`)}
}

func mcpTurn(name string, args map[string]any) fakeai.Turn {
	return fakeai.Turn{ToolCalls: []fakeai.Call{{Name: name, Arguments: args}}}
}

func newHubEnv(t *testing.T, script ...fakeai.Turn) (*env, *fakeHub) {
	e := newEnv(t, script...)
	hub := newFakeHub()
	e.deps.NewHub = func([]config.MCPServer) Hub { return hub }
	return e, hub
}

func TestMCPToolRunsAfterConfirmationAndTheHubStartsBeforeTheRequest(t *testing.T) {
	e, hub := newHubEnv(t, mcpTurn("mcp__fs__read", map[string]any{"path": "/x"}), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "read it"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	view := card.View()
	if view.Target != "mcp" || view.Tag != "MCP · fs" || view.Language != "json" || view.Auto != "" || view.State != StateWaiting {
		t.Fatalf("view = %+v", view)
	}
	card.Run(view.Code)
	e.col.waitFor(isTurnEnded("done"), pos)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.started != 1 || len(hub.calls) != 1 || !strings.HasPrefix(hub.calls[0], "mcp__fs__read ") || !strings.HasSuffix(hub.calls[0], " 5m0s") {
		t.Fatalf("hub = %+v", hub)
	}
	if !containsText(e.col.noteTexts(), "MCP server broken did not start: boom") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	body := e.requestsText()
	if !strings.Contains(body, "The tool call succeeded.") || !strings.Contains(body, "Structured result:") {
		t.Fatalf("the model did not get the output: %s", body)
	}
}

func TestMCPAutoRunRules(t *testing.T) {
	for _, tc := range []struct {
		mode, tool string
		auto       string
	}{
		{"readonly", "mcp__fs__read", "readonly"},
		{"readonly", "mcp__fs__write", ""},
		{"always", "mcp__fs__write", "always"},
		{"off", "mcp__fs__read", ""},
	} {
		e, hub := newHubEnv(t, mcpTurn(tc.tool, map[string]any{}), fakeai.Turn{Content: "ok"})
		e.cfg.AutoRun = tc.mode
		conv := e.start(StartOptions{Text: "go"})
		conv.Begin()
		e.col.waitFor(isCardAdded, 0)
		card := conv.cardList()[0]
		if got := card.View().Auto; got != tc.auto {
			t.Fatalf("%s %s: auto = %q", tc.mode, tc.tool, got)
		}
		if tc.auto == "" {
			card.Reject("no")
		}
		e.col.waitFor(isTurnEnded("done"), 0)
		hub.mu.Lock()
		n := len(hub.calls)
		hub.mu.Unlock()
		if (tc.auto != "") != (n == 1) {
			t.Fatalf("%s %s: %d calls", tc.mode, tc.tool, n)
		}
	}
}

func TestMCPAdminTurnAddsAndRemovesOnlyAfterConfirmation(t *testing.T) {
	entry := map[string]any{"name": "fs", "command": "npx", "args": []any{"-y", "x"}}
	e, hub := newHubEnv(t,
		mcpTurn("add_mcp_server", entry), fakeai.Turn{Content: "added"},
		mcpTurn("remove_mcp_server", map[string]any{"name": "fs"}), fakeai.Turn{Content: "removed"})
	e.cfg.AutoRun = "always" // add/remove never run by themselves
	conv := e.start(StartOptions{Text: "/mcp add the filesystem server"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	view := card.View()
	if view.Auto != "" || view.Target != "mcp-add" || view.Tag != "MCP setup" || view.AutoReason != "MCP servers are only added or removed with your confirmation" {
		t.Fatalf("view = %+v", view)
	}
	hub.mu.Lock()
	if len(hub.added) != 0 {
		t.Fatal("added before the user confirmed")
	}
	hub.mu.Unlock()
	card.Run(view.Code)
	_, pos = e.col.waitFor(isTurnEnded("done"), pos)
	if !strings.Contains(e.requestsText(), "Added fs with 2 tools.") {
		t.Fatalf("answer missing: %s", e.requestsText())
	}
	conv.Send(SendOptions{Text: "/mcp remove it"})
	_, pos = e.col.waitFor(func(ev Event) bool { c, ok := ev.(CardAdded); return ok && c.Card.Target == "mcp-remove" }, pos)
	conv.cardList()[1].Run(conv.cardList()[1].View().Code)
	e.col.waitFor(isTurnEnded("done"), pos)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.added) != 1 || len(hub.removed) != 1 || !strings.Contains(hub.removed[0], `"fs"`) {
		t.Fatalf("hub = %+v", hub)
	}
}

func TestMCPToolsAreOfferedAndAdminToolsOnlyInMCPTurns(t *testing.T) {
	e, _ := newHubEnv(t, fakeai.Turn{Content: "a"}, fakeai.Turn{Content: "b"})
	conv := e.start(StartOptions{Text: "hello"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	conv.Send(SendOptions{Text: "/mcp list"})
	e.col.waitFor(isTurnEnded("done"), pos)
	reqs := e.ai.Requests()
	names := func(i int) string {
		var names []string
		for _, tool := range reqs[i]["tools"].([]any) {
			names = append(names, tool.(map[string]any)["function"].(map[string]any)["name"].(string))
		}
		return strings.Join(names, ",")
	}
	if !strings.Contains(names(0), "mcp__fs__read") || strings.Contains(names(0), "add_mcp_server") {
		t.Fatalf("turn 1: %s", names(0))
	}
	if !strings.Contains(names(1), "add_mcp_server") || !strings.Contains(names(1), "list_mcp_servers") {
		t.Fatalf("/mcp turn: %s", names(1))
	}
	_ = tools.MCPAdminTools
}

// --- CLI agents and the bridge ----------------------------------------------------------------------

type fakeCLI struct {
	mu       sync.Mutex
	messages []agent.Message
	token    string
	admin    bool
	session  string
	restored string
	spec     CLISpec
}

func (f *fakeCLI) Messages() []agent.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Message(nil), f.messages...)
}
func (f *fakeCLI) Model() string                        { return f.spec.Config.AIModel }
func (f *fakeCLI) SetModel(string)                      {}
func (f *fakeCLI) SetAutoRun(string)                    {}
func (f *fakeCLI) SetVision(*bool)                      {}
func (f *fakeCLI) Restore([]agent.Message, []string)    {}
func (f *fakeCLI) Attachments() []string                { return nil }
func (f *fakeCLI) Send(text string, _ []string)         { f.send(text, false) }
func (f *fakeCLI) SendMCPAdmin(text string, _ []string) { f.send(text, true) }
func (f *fakeCLI) Retry()                               {}
func (f *fakeCLI) Cancel()                              {}
func (f *fakeCLI) CurrentCallID() string                { return "" }
func (f *fakeCLI) ToolDefinitions() []tools.Tool        { return nil }
func (f *fakeCLI) SessionToken() string                 { return f.token }
func (f *fakeCLI) MCPAdmin() bool                       { f.mu.Lock(); defer f.mu.Unlock(); return f.admin }
func (f *fakeCLI) Session() string                      { return f.session }
func (f *fakeCLI) RestoreSession(m []agent.Message, _ []string, session string) {
	f.restored = session
	f.messages = append(f.messages[:1], m...)
}
func (f *fakeCLI) send(text string, admin bool) {
	f.mu.Lock()
	f.admin = admin
	f.messages = append(f.messages, agent.Message{"role": "user", "content": text}, agent.Message{"role": "assistant", "content": "done"})
	f.mu.Unlock()
	f.spec.OnEvent("text", "done")
	f.spec.OnEvent("done", nil)
}

func newCLIEnv(t *testing.T) (*env, *fakeHub, *fakeCLI) {
	e, hub := newHubEnv(t)
	cli := &fakeCLI{token: "secret-token", session: "sess-1", messages: []agent.Message{{"role": "system", "content": "p"}}}
	e.cfg.Agent = "claude"
	e.cfg.AIModel = "sonnet"
	e.deps.RawConfig = func() *config.RawConfig {
		m := config.Example()
		m.Set("agent", "claude")
		m.Set("claude_command", "claude")
		return &config.RawConfig{Map: m}
	}
	e.deps.Endpoint = func() (string, string) { return "/run/x.sock", "tok" }
	e.deps.NewCLIAgent = func(spec CLISpec) (Agent, error) {
		cli.spec = spec
		return cli, nil
	}
	return e, hub, cli
}

func TestCLIAgentIsMadeFromTheFactoryAndSavesItsSession(t *testing.T) {
	e, _, cli := newCLIEnv(t)
	conv := e.start(StartOptions{Text: "hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	if cli.spec.Address != "/run/x.sock" || cli.spec.Token != "tok" || !strings.Contains(cli.spec.SystemPrompt, "MCP") {
		t.Fatalf("spec = %+v", cli.spec)
	}
	saved := history.Load(conv.ID())
	if saved.Agent != "claude" || saved.Session != "sess-1" {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestCLIAgentWithoutAFactoryIsAProblem(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	e.deps.NewCLIAgent = nil
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	if _, err := e.app.ReadyConfig(); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("err = %v", err)
	}
}

func TestBridgeCallsNeedTheSessionToken(t *testing.T) {
	e, hub, _ := newCLIEnv(t)
	conv := e.start(StartOptions{Text: "hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	ctx := context.Background()
	for _, token := range []string{"", "wrong"} {
		if got := e.app.ExecuteForBridge(ctx, token, "p", "result = 1", "chemotion", ""); got != ClosedText {
			t.Fatalf("token %q: %q", token, got)
		}
	}
	if got := e.app.ExecuteForBridge(ctx, "secret-token", "p", "x", "jupyter", ""); got != "Not run: unknown target jupyter." {
		t.Fatal(got)
	}
	if got := e.app.ExecuteForBridge(ctx, "secret-token", "p", "{}", "mcp-add", ""); got != "Not run: MCP servers can only be changed in a turn whose message starts with /mcp." {
		t.Fatal(got)
	}
	if got := e.app.ExecuteForBridge(ctx, "secret-token", "p", "  ", "chemotion", ""); got != "No code given." {
		t.Fatal(got)
	}
	// an MCP call with the right token becomes a card, and waits for the user
	e.cfg.AutoRun = "off"
	done := make(chan string, 1)
	go func() { done <- e.app.ExecuteForBridge(ctx, "secret-token", "read", "{}", "mcp", "mcp__fs__read") }()
	_, _ = e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run(card.View().Code)
	if got := <-done; !strings.Contains(got, "The tool call succeeded.") {
		t.Fatalf("answer = %q", got)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.calls) != 1 {
		t.Fatalf("calls = %v", hub.calls)
	}
}

func TestBridgeRejectsTheCardWhenTheCLIIsGone(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	conv := e.start(StartOptions{Text: "hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan string, 1)
	go func() { done <- e.app.ExecuteForBridge(ctx, "secret-token", "p", "result = 1", "chemotion", "") }()
	e.col.waitFor(isCardAdded, 0)
	cancel() // the CLI was stopped: its connection closed
	if got := <-done; got != "Not run: the user stopped the assistant." {
		t.Fatalf("answer = %q", got)
	}
	deadline := time.Now().Add(wait)
	for conv.cardList()[0].View().State != StateFailed {
		if time.Now().After(deadline) {
			t.Fatal("the card still waits")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := conv.cardList()[0].View().Status; st != "Not run: the assistant was stopped." {
		t.Fatalf("status = %q", st)
	}
}

func TestBridgeMCPAdminOnlyInAMCPTurnAndToolsList(t *testing.T) {
	e, hub, _ := newCLIEnv(t)
	conv := e.start(StartOptions{Text: "/mcp add it"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	ctx := context.Background()
	done := make(chan string, 1)
	go func() { done <- e.app.ExecuteForBridge(ctx, "secret-token", "add", `{"name":"fs"}`, "mcp-add", "") }()
	e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run(card.View().Code)
	if got := <-done; !strings.Contains(got, "Added fs") {
		t.Fatalf("answer = %q", got)
	}
	// tools list: starts the servers, problems become notes
	answer := e.app.MCPForBridge(ctx, "secret-token", "mcp_tools").(map[string]any)
	if tools, _ := answer["tools"].([]map[string]any); len(tools) != 1 || tools[0]["name"] != "mcp__fs__read" {
		t.Fatalf("answer = %v", answer)
	}
	if got := e.app.MCPForBridge(ctx, "secret-token", "mcp_list").(map[string]any); got["text"] != "fs: running" {
		t.Fatalf("list = %v", got)
	}
	if got := e.app.MCPForBridge(ctx, "nope", "mcp_tools").(map[string]any); got["text"] != "This ChemAssistent conversation is closed." {
		t.Fatalf("closed = %v", got)
	}
	hub.mu.Lock()
	started := hub.started
	hub.mu.Unlock()
	if started != 1 {
		t.Fatalf("started = %d", started)
	}
}

func TestClosingTheConversationClosesTheHub(t *testing.T) {
	e, hub := newHubEnv(t, fakeai.Turn{Content: "a"})
	conv := e.start(StartOptions{Text: "x"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()
	select {
	case <-hub.closed:
	default:
		t.Fatal("the hub is still open")
	}
}

// With several tabs open a bridge call goes to the conversation whose CLI has that session token, not
// to the active one.
func TestBridgeCallsGoToTheConversationOfTheirToken(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	var clis []*fakeCLI
	e.deps.NewCLIAgent = func(spec CLISpec) (Agent, error) {
		cli := &fakeCLI{token: "token-" + string(rune('a'+len(clis))), session: "s", spec: spec,
			messages: []agent.Message{{"role": "system", "content": "p"}}}
		clis = append(clis, cli)
		return cli, nil
	}
	first := e.start(StartOptions{Empty: true})
	first.Begin()
	second := e.start(StartOptions{Empty: true})
	second.Begin()
	if e.app.Current() != second {
		t.Fatal("the newest conversation is the active one")
	}
	ctx := context.Background()
	done := make(chan string, 1)
	go func() { done <- e.app.ExecuteForBridge(ctx, "token-a", "p", "result = 1", "chemotion", "") }()
	e.col.waitFor(isCardAdded, 0)
	if len(first.cardList()) != 1 || len(second.cardList()) != 0 {
		t.Fatalf("cards: first %d, second %d", len(first.cardList()), len(second.cardList()))
	}
	first.cardList()[0].Reject("")
	<-done
	// closing the first one: its token is not served any more
	first.Close()
	first.Wait()
	if got := e.app.ExecuteForBridge(ctx, "token-a", "p", "result = 1", "chemotion", ""); got != ClosedText {
		t.Fatalf("after close: %q", got)
	}
}
