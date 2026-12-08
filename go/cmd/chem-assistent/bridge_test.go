package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/StarmanMartin/ChemAssistent/go/internal/cliagent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
)

// This test binary plays three parts, chosen on start (never the real
// claude/codex, and no GTK):
//   - `mcp-bridge <session file>`: the bridge (runMCPBridge), as the CLIs start it;
//   - FAKE_CLI=claude|codex: a fake CLI that finds the bridge on its command line
//     like the real one does, speaks MCP to it, and prints a stream of JSON events;
//   - otherwise the tests.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mcp-bridge" {
		os.Exit(runMCPBridge(os.Args[2:]))
	}
	if role := os.Getenv("FAKE_CLI"); role != "" {
		fakeCLI(role)
		return
	}
	os.Exit(m.Run())
}

// ---- the app's end of ipc -----------------------------------------------------------

type execCall struct{ session, purpose, code, target, tool string }

type appStub struct {
	mu      sync.Mutex
	calls   []execCall
	token   string
	chem    []any // G18: the "chemotion_tools" of the mcp_tools answer
	answer  func(ctx context.Context, c execCall) string
	cancels chan struct{}
}

func (a *appStub) Show()   {}
func (a *appStub) Hotkey() {}
func (a *appStub) Execute(ctx context.Context, session, purpose, code, target, tool string) string {
	c := execCall{session, purpose, code, target, tool}
	a.mu.Lock()
	a.calls = append(a.calls, c)
	answer := a.answer
	a.mu.Unlock()
	if answer != nil {
		return answer(ctx, c)
	}
	return "ran: " + code
}
func (a *appStub) MCP(ctx context.Context, session, kind string) any {
	if kind == ipc.TypeMCPList {
		return map[string]any{"text": "Servers: none"}
	}
	if a.chem != nil {
		return map[string]any{"tools": []any{}, "chemotion_tools": a.chem}
	}
	return map[string]any{"tools": []any{
		map[string]any{"name": "mcp__srv__echo", "description": "[MCP server srv] Echo.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
			"annotations": map[string]any{"readOnlyHint": true}},
		map[string]any{"name": "other-without-prefix"},
	}}
}

func (a *appStub) recorded() []execCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]execCall(nil), a.calls...)
}

// startApp listens on a short temp socket (AF_UNIX paths are limited to ~100
// bytes); the real socket of an installed app is never touched.
func startApp(t *testing.T) (*appStub, *ipc.Server) {
	t.Helper()
	dir, err := os.MkdirTemp("", "br")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	app := &appStub{}
	server := ipc.NewServer(ipc.Config{Socket: filepath.Join(dir, "s.sock"), EndpointFile: filepath.Join(dir, "e.json")}, app)
	if err := server.Listen(); err != nil {
		t.Skipf("no socket: %v", err) // e.g. Windows without AF_UNIX in the sandbox
	}
	t.Cleanup(server.Close)
	app.token = server.Token()
	return app, server
}

func isolate(t *testing.T) string {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	t.Setenv("CHEMASSISTENT_WORKSPACE", filepath.Join(root, "workspace"))
	return root
}

// connect starts the bridge in this process (runBridge on an in-memory
// transport) and returns an MCP client session.
func connect(t *testing.T, s cliagent.SessionFile) *sdk.ClientSession {
	t.Helper()
	clientT, serverT := sdk.NewInMemoryTransports()
	file := filepath.Join(t.TempDir(), "session.json")
	if err := cliagent.WriteSession(file, s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- runBridge([]string{"--session-file", file}, serverT) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "test-cli", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		session.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the bridge did not end with its client")
		}
	})
	return session
}

func names(t *testing.T, s *sdk.ClientSession) []string {
	t.Helper()
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range list.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func callTool(t *testing.T, s *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	result, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

func text(r *sdk.CallToolResult) string {
	var parts []string
	for _, c := range r.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func session(server *ipc.Server, token string, extra func(*cliagent.SessionFile)) cliagent.SessionFile {
	s := cliagent.SessionFile{Address: server.Address(), Token: server.Token(), Session: token, AutoRun: "off"}
	if extra != nil {
		extra(&s)
	}
	return s
}

// ---- tests --------------------------------------------------------------------------------

func TestBridgeToolsAndExecute(t *testing.T) {
	root := isolate(t)
	app, server := startApp(t)
	s := connect(t, session(server, "conv-1", func(s *cliagent.SessionFile) {
		s.Roots = []string{filepath.Join(root, "workspace")}
		s.Workspace = filepath.Join(root, "workspace")
	}))
	// The SDK lists tools sorted by name (Python listed them in definition order); the app's MCP tools come last.
	want := []string{"execute_python", "grep", "list_files", "read_file", "save_lesson", "view_page", "srv__echo"}
	if got := names(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("tools: %v", got)
	}
	list, _ := s.ListTools(context.Background(), nil)
	for _, tool := range list.Tools {
		switch tool.Name {
		case "execute_python":
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint || !strings.Contains(tool.Description, "confirm") {
				t.Errorf("execute_python: %+v", tool)
			}
		case "read_file", "view_page", "srv__echo":
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s is not read-only", tool.Name)
			}
		}
	}

	r := callTool(t, s, "execute_python", map[string]any{"purpose": "Count", "code": "print(1)"})
	if r.IsError || text(r) != "ran: print(1)" {
		t.Fatalf("execute: %+v", r)
	}
	if calls := app.recorded(); !reflect.DeepEqual(calls, []execCall{{"conv-1", "Count", "print(1)", "chemotion", ""}}) {
		t.Fatalf("app saw %+v", calls)
	}
	r = callTool(t, s, "execute_python", map[string]any{"code": "  \n"})
	if !r.IsError || text(r) != "Error: No code given." || len(app.recorded()) != 1 {
		t.Fatalf("empty code: %+v", r)
	}

	// An MCP server's tool becomes a card with target mcp.
	r = callTool(t, s, "srv__echo", map[string]any{"text": "héllo"})
	if r.IsError {
		t.Fatalf("mcp call: %+v", r)
	}
	last := app.recorded()[1]
	if last.target != "mcp" || last.tool != "mcp__srv__echo" || last.session != "conv-1" ||
		!strings.Contains(last.purpose, "srv") || last.code != "{\n  \"text\": \"héllo\"\n}" {
		t.Fatalf("mcp card: %+v", last)
	}

	// Unknown tools, and admin tools outside a /mcp turn, are tool errors.
	r = callTool(t, s, "add_mcp_server", map[string]any{"name": "x"})
	if !r.IsError || !strings.Contains(text(r), "only be added or removed in a turn whose message starts with /mcp") {
		t.Fatalf("admin outside /mcp: %+v", r)
	}
	r = callTool(t, s, "nope", nil)
	if !r.IsError || !strings.HasPrefix(text(r), "Error: There is no tool nope. Use execute_python, read_file") {
		t.Fatalf("unknown: %+v", r)
	}
	if len(app.recorded()) != 2 {
		t.Fatalf("a refused call reached the app: %+v", app.recorded())
	}
}

func TestBridgeFileTools(t *testing.T) {
	root := isolate(t)
	workspace := filepath.Join(root, "workspace")
	attach := filepath.Join(root, "attached")
	for _, d := range []string{workspace, attach} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, content string) {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(workspace, "CHEMOTION_API.md"), "one\ntwo needle\nthree\n")
	write(filepath.Join(attach, "notes.txt"), "attached text\n")
	outside := filepath.Join(root, "secret.txt")
	write(outside, "no")
	var pic bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	_ = png.Encode(&pic, img)
	write(filepath.Join(attach, "pic.png"), pic.String())

	_, server := startApp(t)
	full := func(s *cliagent.SessionFile) {
		s.Roots = []string{workspace, attach}
		s.Workspace = workspace
	}
	s := connect(t, session(server, "c", full))

	r := callTool(t, s, "read_file", map[string]any{"path": "CHEMOTION_API.md"})
	if r.IsError || !strings.Contains(text(r), "two needle") {
		t.Fatalf("read_file: %q", text(r))
	}
	r = callTool(t, s, "grep", map[string]any{"pattern": "needle"})
	if r.IsError || !strings.Contains(text(r), "CHEMOTION_API.md:2") {
		t.Fatalf("grep: %q", text(r))
	}
	r = callTool(t, s, "list_files", map[string]any{"path": attach})
	if r.IsError || !strings.Contains(text(r), "notes.txt") {
		t.Fatalf("list_files: %q", text(r))
	}
	r = callTool(t, s, "read_file", map[string]any{"path": outside})
	if !r.IsError || !strings.HasPrefix(text(r), "Error: ") {
		t.Fatalf("outside the roots: %+v %q", r.IsError, text(r))
	}
	r = callTool(t, s, "view_page", map[string]any{"path": filepath.Join(attach, "pic.png")})
	if r.IsError || len(r.Content) != 2 {
		t.Fatalf("view_page: %+v %q", r.IsError, text(r))
	}
	image, ok := r.Content[1].(*sdk.ImageContent)
	if !ok || image.MIMEType != "image/png" || !bytes.HasPrefix(image.Data, []byte("\x89PNG")) {
		t.Fatalf("image block: %#v", r.Content[1])
	}
	if strings.Contains(text(r), "next message") || !strings.Contains(text(r), "the image follows") {
		t.Fatalf("view_page text: %q", text(r))
	}

	// vision: false leaves view_page out.
	no := false
	s2 := connect(t, session(server, "c", func(s *cliagent.SessionFile) { full(s); s.Vision = &no }))
	if got := names(t, s2); slicesHas(got, "view_page") {
		t.Fatalf("view_page offered without vision: %v", got)
	}
	r = callTool(t, s2, "view_page", map[string]any{"path": filepath.Join(attach, "pic.png")})
	if !r.IsError {
		t.Fatal("view_page worked without vision")
	}
}

func slicesHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestBridgeLessonsAndDeveloper(t *testing.T) {
	root := isolate(t)
	_, server := startApp(t)
	s := connect(t, session(server, "c", func(s *cliagent.SessionFile) { s.Workspace = filepath.Join(root, "workspace") }))
	r := callTool(t, s, "save_lesson", map[string]any{"key": "my-lesson", "topic": "chemotion_api", "text": "Use X not Y."})
	if r.IsError || !strings.HasPrefix(text(r), "Lesson ") {
		t.Fatalf("save_lesson: %q", text(r))
	}
	saved, err := os.ReadFile(filepath.Join(root, "state", "chem-assistent", "lessons.md"))
	if err != nil || !strings.Contains(string(saved), "## my-lesson") || !strings.Contains(string(saved), "Use X not Y.") {
		t.Fatalf("lessons.md: %q %v", saved, err)
	}
	r = callTool(t, s, "save_lesson", map[string]any{"key": "my-lesson", "remove": true})
	if r.IsError || !strings.HasPrefix(text(r), "Lesson ") {
		t.Fatalf("remove: %q", text(r))
	}
	if slicesHas(names(t, s), "report_api_bug") {
		t.Fatal("report_api_bug without developer mode")
	}
	r = callTool(t, s, "report_api_bug", map[string]any{"title": "x", "description": "y"})
	if !r.IsError {
		t.Fatal("report_api_bug answered without developer mode")
	}

	// Developer mode offers it; with no config it fails with the config's message (nothing is sent anywhere).
	d := connect(t, session(server, "c", func(s *cliagent.SessionFile) { s.Developer = true; s.Model = "m (CLI)" }))
	if got := names(t, d); !slicesHas(got, "report_api_bug") {
		t.Fatalf("tools: %v", got)
	}
	r = callTool(t, d, "report_api_bug", map[string]any{"title": "x", "description": "y"})
	if !r.IsError || !strings.HasPrefix(text(r), "Error: ") {
		t.Fatalf("report without config: %q", text(r))
	}
}

func TestBridgeMCPAdmin(t *testing.T) {
	isolate(t)
	app, server := startApp(t)
	s := connect(t, session(server, "c", func(s *cliagent.SessionFile) { s.MCPAdmin = true }))
	got := names(t, s)
	if !slicesHas(got, "list_mcp_servers") || !slicesHas(got, "add_mcp_server") || !slicesHas(got, "remove_mcp_server") {
		t.Fatalf("admin tools missing: %v", got)
	}
	r := callTool(t, s, "list_mcp_servers", nil)
	if r.IsError || text(r) != "Servers: none" {
		t.Fatalf("list: %q", text(r))
	}
	r = callTool(t, s, "add_mcp_server", map[string]any{"name": "fs", "command": "npx", "args": []string{"-y", "pkg"}})
	if r.IsError {
		t.Fatalf("add: %q", text(r))
	}
	r = callTool(t, s, "remove_mcp_server", map[string]any{"name": "fs"})
	if r.IsError {
		t.Fatalf("remove: %q", text(r))
	}
	calls := app.recorded()
	if len(calls) != 2 || calls[0].target != "mcp-add" || calls[1].target != "mcp-remove" ||
		calls[0].purpose != "Add the MCP server fs" || calls[1].purpose != "Remove the MCP server fs" ||
		calls[1].code != `{"name": "fs"}` {
		t.Fatalf("calls: %+v", calls)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(calls[0].code), &entry); err != nil || entry["name"] != "fs" || entry["command"] != "npx" {
		t.Fatalf("add code: %q %v", calls[0].code, err)
	}
	if list, _ := s.ListTools(context.Background(), nil); list.Tools[len(list.Tools)-1].Annotations == nil {
		t.Fatal("annotations")
	}
}

func TestBridgeAppGone(t *testing.T) {
	isolate(t)
	s := connect(t, cliagent.SessionFile{Address: filepath.Join(t.TempDir(), "none.sock"), Token: "t", Session: "c", AutoRun: "off"})
	if got := names(t, s); slicesHas(got, "srv__echo") || len(got) != 6 { // the CLI goes on with the built-in tools
		t.Fatalf("tools: %v", got)
	}
	r := callTool(t, s, "execute_python", map[string]any{"code": "1"})
	if !r.IsError || !strings.HasPrefix(text(r), "Error: ChemAssistent did not answer (") || !strings.HasSuffix(text(r), " Nothing ran.") {
		t.Fatalf("no app: %q", text(r))
	}
}

func TestBridgeWaitsForTheUserAndCancels(t *testing.T) {
	isolate(t)
	app, server := startApp(t)
	release := make(chan string)
	gone := make(chan struct{}, 1)
	app.answer = func(ctx context.Context, c execCall) string {
		select {
		case answer := <-release:
			return answer
		case <-ctx.Done():
			gone <- struct{}{}
			return ""
		}
	}
	s := connect(t, session(server, "c", nil))

	// While a card waits, the bridge still answers pings (and a second call).
	answered := make(chan string, 1)
	go func() {
		r, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: "execute_python", Arguments: map[string]any{"code": "1"}})
		if err != nil {
			answered <- "ERR " + err.Error()
			return
		}
		answered <- text(r)
	}()
	waitFor(t, func() bool { return len(app.recorded()) == 1 })
	listed := make(chan []string, 1)
	go func() { listed <- names(t, s) }()
	select {
	case got := <-listed:
		if len(got) != 7 {
			t.Fatalf("tools: %v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge does not answer while a card waits")
	}
	release <- "decided by the user"
	if got := <-answered; got != "decided by the user" {
		t.Fatalf("answer %q", got)
	}

	// A call the CLI cancels abandons the card.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = s.CallTool(ctx, &sdk.CallToolParams{Name: "execute_python", Arguments: map[string]any{"code": "2"}})
		close(done)
	}()
	waitFor(t, func() bool { return len(app.recorded()) == 2 })
	cancel()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the app was not told that the CLI went away")
	}
	<-done
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestBridgeUsage(t *testing.T) {
	if runBridge(nil, nil) != 2 || runBridge([]string{"a", "b", "c"}, nil) != 2 {
		t.Fatal("usage")
	}
	if runBridge([]string{"/nonexistent/session.json"}, nil) != 1 {
		t.Fatal("missing session file")
	}
}

// ---- the whole chain: agent -> fake CLI -> bridge process -> ipc -> app --------------------------

// fakeCLI is claude/codex: it finds the bridge's command line where the real
// CLI would (claude: the --mcp-config file; codex: -c mcp_servers.chemotion.*),
// starts it and speaks MCP, asks execute_python to run the prompt on stdin as
// code, then prints the answer in the CLI's event format.
func fakeCLI(role string) {
	prompt, _ := readAll(os.Stdin)
	var command string
	var args []string
	argv := os.Args[1:]
	for i, a := range argv {
		switch {
		case role == "claude" && a == "--mcp-config":
			var cfg struct {
				MCPServers map[string]struct {
					Command string   `json:"command"`
					Args    []string `json:"args"`
				} `json:"mcpServers"`
			}
			raw, _ := os.ReadFile(argv[i+1])
			_ = json.Unmarshal(raw, &cfg)
			command, args = cfg.MCPServers["chemotion"].Command, cfg.MCPServers["chemotion"].Args
		case role == "codex" && a == "-c" && strings.HasPrefix(argv[i+1], "mcp_servers.chemotion.command="):
			_ = json.Unmarshal([]byte(strings.TrimPrefix(argv[i+1], "mcp_servers.chemotion.command=")), &command)
		case role == "codex" && a == "-c" && strings.HasPrefix(argv[i+1], "mcp_servers.chemotion.args="):
			_ = json.Unmarshal([]byte(strings.TrimPrefix(argv[i+1], "mcp_servers.chemotion.args=")), &args)
		}
	}
	emit := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Println(string(data))
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "fake cli:", err)
		os.Exit(3)
	}
	ctx := context.Background()
	client := sdk.NewClient(&sdk.Implementation{Name: "fake-" + role, Version: "1"}, nil)
	session, err := client.Connect(ctx, &sdk.CommandTransport{Command: exec.Command(command, args...)}, nil)
	if err != nil {
		fail(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		fail(err)
	}
	var toolNames []string
	for _, tool := range tools.Tools {
		toolNames = append(toolNames, tool.Name)
	}
	answer := ""
	if strings.Contains(prompt, "wait") {
		emit(map[string]any{"type": "system", "session_id": "sess-wait", "thread_id": "sess-wait"})
		os.Stdout.Sync()
	}
	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "execute_python",
		Arguments: map[string]any{"purpose": "From the fake " + role, "code": "print('" + strings.TrimSpace(prompt) + "')"}})
	if err != nil {
		fail(err)
	}
	for _, c := range result.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			answer += tc.Text
		}
	}
	answer += " [tools: " + strings.Join(toolNames, ",") + "]"
	if role == "claude" {
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-sess"})
		emit(map[string]any{"type": "assistant", "session_id": "claude-sess", "message": map[string]any{"id": "m1", "content": []any{
			map[string]any{"type": "tool_use", "name": "mcp__chemotion__execute_python", "input": map[string]any{"code": "x"}},
			map[string]any{"type": "text", "text": answer}}}})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": "claude-sess"})
		return
	}
	emit(map[string]any{"type": "thread.started", "thread_id": "codex-thread"})
	emit(map[string]any{"type": "item.completed", "item": map[string]any{"type": "mcp_tool_call", "tool": "execute_python", "arguments": map[string]any{}}})
	emit(map[string]any{"type": "item.completed", "item": map[string]any{"type": "agent_message", "text": answer}})
	emit(map[string]any{"type": "turn.completed"})
}

func readAll(f *os.File) (string, error) {
	var b bytes.Buffer
	_, err := b.ReadFrom(f)
	return b.String(), err
}

type chain struct {
	agent  *cliagent.CliAgent
	app    *appStub
	mu     sync.Mutex
	events []string
	text   strings.Builder
}

func newChain(t *testing.T, cli string) *chain {
	root := isolate(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	app, server := startApp(t)
	c := &chain{app: app}
	c.agent = cliagent.New(cliagent.Options{
		Config:       config.Config{Agent: cli, AgentCommand: exe},
		SystemPrompt: "system", AutoRun: "off", Address: server.Address(), Token: server.Token(),
		Workspace: filepath.Join(root, "workspace"), StateDir: filepath.Join(root, "state"),
		Bridge: []string{exe, "mcp-bridge"}, Env: []string{"FAKE_CLI=" + cli},
		OnEvent: func(kind string, data any) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if kind == "text" {
				c.text.WriteString(data.(string))
				return
			}
			c.events = append(c.events, kind)
			if kind == "error" {
				c.text.WriteString("ERROR: " + data.(string))
			}
		},
	})
	return c
}

func TestChainFakeCLIs(t *testing.T) {
	for _, cli := range []string{"claude", "codex"} {
		t.Run(cli, func(t *testing.T) {
			c := newChain(t, cli)
			c.agent.Send("hello", nil)
			c.mu.Lock()
			events, text := append([]string(nil), c.events...), c.text.String()
			c.mu.Unlock()
			if events[len(events)-1] != "done" {
				t.Fatalf("events %v text %q", events, text)
			}
			calls := c.app.recorded()
			if len(calls) != 1 || calls[0].session != c.agent.SessionToken() || calls[0].code != "print('hello')" ||
				calls[0].purpose != "From the fake "+cli || calls[0].target != "chemotion" {
				t.Fatalf("app calls: %+v (token %q)", calls, c.agent.SessionToken())
			}
			if !strings.HasPrefix(text, "ran: print('hello') [tools: execute_python,grep,list_files,read_file,save_lesson,view_page,srv__echo]") {
				t.Fatalf("answer: %q", text)
			}
			want := map[string]string{"claude": "claude-sess", "codex": "codex-thread"}[cli]
			if c.agent.Session() != want {
				t.Fatalf("session %q", c.agent.Session())
			}
		})
	}
}

func TestChainCancelEndsTheBridgeAndAbandonsTheCard(t *testing.T) {
	c := newChain(t, "claude")
	gone := make(chan struct{}, 1)
	c.app.answer = func(ctx context.Context, _ execCall) string {
		<-ctx.Done() // the user never decides
		gone <- struct{}{}
		return ""
	}
	done := make(chan struct{})
	go func() { c.agent.Send("wait", nil); close(done) }()
	waitFor(t, func() bool { return len(c.app.recorded()) == 1 })
	c.agent.Cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Cancel did not end the turn")
	}
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the app's card was not abandoned (the bridge survived the CLI)")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.events[len(c.events)-1] != "stopped" {
		t.Fatalf("events %v", c.events)
	}
}

// G18: the app's visible chemotion_ tools are offered to the CLI and a call is an "execute" request with
// the prefixed name as tool and the raw arguments as code (the app renders it).
func TestBridgeChemotionTools(t *testing.T) {
	isolate(t)
	app, server := startApp(t)
	app.chem = []any{
		map[string]any{"name": "chemotion_get_sample", "description": "Get. (Reads only.)",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}},
			"annotations": map[string]any{"readOnlyHint": true}},
		map[string]any{"name": "chemotion_delete_sample", "description": "Delete.",
			"inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": false}},
	}
	s := connect(t, session(server, "conv-1", nil))
	got := names(t, s)
	for _, want := range []string{"chemotion_get_sample", "chemotion_delete_sample", "execute_python"} {
		found := false
		for _, n := range got {
			found = found || n == want
		}
		if !found {
			t.Fatalf("tools %v lack %s", got, want)
		}
	}
	list, _ := s.ListTools(context.Background(), nil)
	for _, tool := range list.Tools {
		if tool.Name == "chemotion_get_sample" && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
			t.Errorf("get_sample is not read-only")
		}
		if tool.Name == "chemotion_delete_sample" && tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			t.Errorf("delete_sample is read-only")
		}
	}
	r := callTool(t, s, "chemotion_get_sample", map[string]any{"id": 3})
	if r.IsError || !strings.HasPrefix(text(r), "ran: ") {
		t.Fatalf("call: %+v", r)
	}
	c := app.recorded()
	if len(c) != 1 || c[0].tool != "chemotion_get_sample" || c[0].target != "chemotion" || c[0].session != "conv-1" ||
		!strings.Contains(c[0].code, `"id"`) {
		t.Fatalf("app saw %+v", c)
	}
}
