package cliagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// The fake CLI: this test binary started as the "claude"/"codex" program
// (AgentCommand is its path, FAKE_CLI selects the role). It records its
// arguments, standard input and the files of the temp folder, prints the
// scripted JSON event stream and exits with the scripted code. Real claude
// and codex are never run.
//
// FAKE_SCRIPT is a JSON file: {"lines": [...events or raw strings...],
// "exit": n, "stderr": "...", "sleep": seconds (after the lines)}.
// FAKE_OUT is a folder for argv.json, stdin.txt and copies of the files in
// the --mcp-config / --system-prompt-file / session file.
type fakeScript struct {
	Lines  []any   `json:"lines"`
	Exit   int     `json:"exit"`
	Stderr string  `json:"stderr"`
	Sleep  float64 `json:"sleep"`
}

func TestMain(m *testing.M) {
	if os.Getenv("FAKE_CLI") == "" {
		os.Exit(m.Run())
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		os.Stdout.WriteString("fake-cli 1.2.3 (test)\nsecond line\n")
		return
	}
	out := os.Getenv("FAKE_OUT")
	argv, _ := json.Marshal(os.Args[1:])
	stdin := new(strings.Builder)
	buf := make([]byte, 1<<16)
	for {
		n, err := os.Stdin.Read(buf)
		stdin.Write(buf[:n])
		if err != nil {
			break
		}
	}
	n := 1
	for {
		if _, err := os.Stat(filepath.Join(out, "argv-"+itoa(n)+".json")); err != nil {
			break
		}
		n++
	}
	_ = os.WriteFile(filepath.Join(out, "argv-"+itoa(n)+".json"), argv, 0o600)
	_ = os.WriteFile(filepath.Join(out, "stdin-"+itoa(n)+".txt"), []byte(stdin.String()), 0o600)
	// Copies of the temp folder's files (it is deleted when the turn ends).
	for i, a := range os.Args {
		if i > 0 && (a == "--mcp-config" || a == "--system-prompt-file") && i+1 < len(os.Args) {
			data, _ := os.ReadFile(os.Args[i+1])
			_ = os.WriteFile(filepath.Join(out, itoa(n)+"-"+filepath.Base(os.Args[i+1])), data, 0o600)
			if filepath.Base(os.Args[i+1]) == "mcp.json" {
				var cfg struct {
					MCPServers map[string]struct {
						Args []string `json:"args"`
					} `json:"mcpServers"`
				}
				if json.Unmarshal(data, &cfg) == nil {
					args := cfg.MCPServers["chemotion"].Args
					if len(args) > 0 {
						session, _ := os.ReadFile(args[len(args)-1])
						_ = os.WriteFile(filepath.Join(out, itoa(n)+"-session.json"), session, 0o600)
					}
				}
			}
		}
	}
	var script fakeScript
	raw, _ := os.ReadFile(os.Getenv("FAKE_SCRIPT"))
	_ = json.Unmarshal(raw, &script)
	for _, line := range script.Lines {
		if s, ok := line.(string); ok {
			os.Stdout.WriteString(s + "\n")
			continue
		}
		data, _ := json.Marshal(line)
		os.Stdout.Write(append(data, '\n'))
	}
	if script.Stderr != "" {
		os.Stderr.WriteString(script.Stderr + "\n")
	}
	if script.Sleep > 0 {
		time.Sleep(time.Duration(script.Sleep * float64(time.Second)))
	}
	os.Exit(script.Exit)
}

func itoa(n int) string { return string(rune('0' + n)) }

type events struct {
	mu   sync.Mutex
	list []string
	text strings.Builder
}

func (e *events) on(kind string, data any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch kind {
	case "text":
		e.text.WriteString(data.(string))
		return
	case "tool", "error":
		e.list = append(e.list, kind+":"+data.(string))
		return
	}
	e.list = append(e.list, kind)
}

func (e *events) kinds() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.list...)
}

type rig struct {
	t      *testing.T
	agent  *CliAgent
	events *events
	out    string
	script string
	state  string
}

func newRig(t *testing.T, cli string, mutate func(*Options)) *rig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := &rig{t: t, events: &events{}, out: filepath.Join(dir, "out"), script: filepath.Join(dir, "script.json"),
		state: filepath.Join(dir, "state")}
	for _, d := range []string{r.out, r.state, filepath.Join(dir, "ws")} {
		must(t, os.MkdirAll(d, 0o755))
	}
	opts := Options{
		Config:       config.Config{Agent: cli, AgentCommand: exe, AIModel: "", DeveloperMode: false},
		SystemPrompt: "You are the assistant {with braces}.",
		OnEvent:      r.events.on, AutoRun: "readonly", Address: "/tmp/test.sock", Token: "tok",
		SessionToken: "sess-1", Workspace: filepath.Join(dir, "ws"), StateDir: r.state,
		HistoryDir: filepath.Join(dir, "history"), Bridge: []string{"/path/to/bridge", "mcp-bridge"},
		Env: []string{"FAKE_CLI=" + cli, "FAKE_OUT=" + r.out, "FAKE_SCRIPT=" + r.script},
	}
	if mutate != nil {
		mutate(&opts)
	}
	r.agent = New(opts)
	return r
}

func (r *rig) play(s fakeScript) {
	data, _ := json.Marshal(s)
	must(r.t, os.WriteFile(r.script, data, 0o600))
}

func (r *rig) argv(n int) []string {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.out, "argv-"+itoa(n)+".json"))
	if err != nil {
		r.t.Fatalf("no run %d: %v", n, err)
	}
	var argv []string
	must(r.t, json.Unmarshal(raw, &argv))
	return argv
}

func (r *rig) stdin(n int) string {
	raw, _ := os.ReadFile(filepath.Join(r.out, "stdin-"+itoa(n)+".txt"))
	return string(raw)
}

func (r *rig) file(name string) string {
	raw, err := os.ReadFile(filepath.Join(r.out, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(raw)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func has(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func index(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

type jm = map[string]any

// ---- Claude Code -----------------------------------------------------------------

func claudeStream(sessionID string) []any {
	return []any{
		jm{"type": "system", "subtype": "init", "session_id": sessionID, "tools": []string{}},
		jm{"type": "stream_event", "session_id": sessionID, "event": jm{"type": "message_start", "message": jm{"id": "msg_1"}}},
		jm{"type": "stream_event", "event": jm{"type": "content_block_start", "content_block": jm{"type": "thinking"}}},
		jm{"type": "stream_event", "event": jm{"type": "content_block_start", "content_block": jm{"type": "text"}}},
		jm{"type": "stream_event", "event": jm{"type": "content_block_delta", "delta": jm{"type": "text_delta", "text": "Let me "}}},
		jm{"type": "stream_event", "event": jm{"type": "content_block_delta", "delta": jm{"type": "text_delta", "text": "look."}}},
		jm{"type": "assistant", "session_id": sessionID, "message": jm{"id": "msg_1", "content": []any{
			jm{"type": "text", "text": "Let me look."},
			jm{"type": "tool_use", "name": "mcp__chemotion__read_file", "input": jm{"path": "CHEMOTION_API.md"}},
		}}},
		jm{"type": "user", "message": jm{"content": []any{jm{"type": "tool_result", "content": "..."}}}},
		jm{"type": "stream_event", "event": jm{"type": "message_start", "message": jm{"id": "msg_2"}}},
		jm{"type": "stream_event", "event": jm{"type": "content_block_delta", "delta": jm{"type": "text_delta", "text": "Done: 3 samples."}}},
		jm{"type": "assistant", "message": jm{"id": "msg_2", "content": []any{jm{"type": "text", "text": "Done: 3 samples."}}}},
		jm{"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID, "result": "Done: 3 samples."},
	}
}

func TestClaudeTurn(t *testing.T) {
	r := newRig(t, "claude", func(o *Options) { o.Config.AIModel = "opus" })
	r.play(fakeScript{Lines: claudeStream("sid-1")})
	r.agent.Send("How many samples?", nil)

	if got := r.events.kinds(); got[0] != "thinking" || !strings.HasPrefix(got[1], "tool:") || got[2] != "done" {
		t.Fatalf("events: %v", got)
	}
	if r.events.text.String() != "Let me look.Done: 3 samples." {
		t.Fatalf("text: %q", r.events.text.String())
	}
	msgs := r.agent.Messages()
	if len(msgs) != 3 || msgs[1]["role"] != "user" || msgs[2]["role"] != "assistant" ||
		msgs[2]["content"] != "Let me look.\n\nDone: 3 samples." {
		t.Fatalf("messages: %v", msgs)
	}
	if r.agent.Session() != "sid-1" || r.agent.Busy() {
		t.Fatalf("session %q busy %v", r.agent.Session(), r.agent.Busy())
	}
	argv := r.argv(1)
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
	if !reflect.DeepEqual(argv[:5], want) {
		t.Fatalf("argv: %v", argv)
	}
	joined := " " + strings.Join(argv, " ") + " "
	for _, f := range []string{" --strict-mcp-config ", " --tools  --allowedTools mcp__chemotion --permission-mode dontAsk", " --model opus"} {
		if !strings.Contains(joined, f) {
			t.Errorf("missing %q in %v", f, argv)
		}
	}
	if strings.Contains(joined, "--resume") {
		t.Errorf("first turn resumes: %v", argv)
	}
	if r.stdin(1) != "How many samples?" {
		t.Errorf("stdin %q", r.stdin(1))
	}
	if r.file("1-system-prompt.md") != "You are the assistant {with braces}." {
		t.Errorf("system prompt file: %q", r.file("1-system-prompt.md"))
	}
	var mcp struct {
		MCPServers map[string]struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	must(t, json.Unmarshal([]byte(r.file("1-mcp.json")), &mcp))
	server := mcp.MCPServers["chemotion"]
	if server.Type != "stdio" || server.Command != "/path/to/bridge" || len(server.Args) != 2 || server.Args[0] != "mcp-bridge" ||
		!strings.HasSuffix(server.Args[1], "session.json") {
		t.Fatalf("mcp.json: %+v", server)
	}
	var session SessionFile
	must(t, json.Unmarshal([]byte(r.file("1-session.json")), &session))
	if session.Address != "/tmp/test.sock" || session.Token != "tok" || session.Session != "sess-1" ||
		session.AutoRun != "readonly" || session.Developer || session.MCPAdmin || session.Vision != nil ||
		len(session.Roots) != 1 || !strings.HasSuffix(session.Roots[0], "ws") || !strings.Contains(session.Model, "opus") {
		t.Fatalf("session file: %+v", session)
	}
	// The temp folder is gone, the state dir has no leftovers.
	if entries, _ := os.ReadDir(r.state); len(entries) != 0 {
		t.Fatalf("leftovers: %v", entries)
	}

	// The second message resumes the session; Retry does not add a message.
	r.agent.Send("And the reactions?", nil)
	if argv := r.argv(2); !strings.Contains(strings.Join(argv, " "), "--resume sid-1") {
		t.Fatalf("no resume: %v", argv)
	}
	r.agent.Retry()
	users := 0
	for _, m := range r.agent.Messages() {
		if m["role"] == "user" {
			users++
		}
	}
	if users != 2 || len(r.agent.Messages()) != 6 {
		t.Fatalf("retry added a user message: %d users, %d messages", users, len(r.agent.Messages()))
	}
	if r.stdin(3) != "And the reactions?" {
		t.Fatalf("retry prompt: %q", r.stdin(3))
	}
}

func TestClaudeWithoutPartialMessages(t *testing.T) {
	r := newRig(t, "claude", nil)
	r.play(fakeScript{Lines: []any{
		jm{"type": "assistant", "session_id": "s", "message": jm{"id": "m", "content": []any{
			jm{"type": "text", "text": "Hello."},
			jm{"type": "tool_use", "name": "mcp__chemotion__execute_python", "input": jm{"code": "1"}},
			jm{"type": "tool_use", "name": "mcp__chemotion__save_lesson", "input": jm{}},
			jm{"type": "tool_use", "name": "mcp__chemotion__srv__tool", "input": jm{}},
			jm{"type": "tool_use", "name": "mcp__chemotion__add_mcp_server", "input": jm{}},
			jm{"type": "tool_use", "name": "mcp__chemotion__list_mcp_servers", "input": jm{}},
		}}},
		"this is not json",
		jm{"type": "result", "subtype": "success"},
	}})
	r.agent.Send("hi", nil)
	got := r.events.kinds()
	// execute_python, server__tool and add_mcp_server show cards, not notes.
	if !has(got, "tool:Used save_lesson") || !has(got, "tool:Listed the MCP servers") || got[len(got)-1] != "done" {
		t.Fatalf("events: %v", got)
	}
	for _, k := range got {
		if strings.Contains(k, "execute_python") || strings.Contains(k, "srv__tool") || strings.Contains(k, "add_mcp_server") {
			t.Fatalf("a card tool got a note: %v", got)
		}
	}
	if r.events.text.String() != "Hello." {
		t.Fatalf("text %q", r.events.text.String())
	}
}

func TestClaudeFailure(t *testing.T) {
	r := newRig(t, "claude", nil)
	r.play(fakeScript{Exit: 1, Stderr: "boom on stderr", Lines: []any{
		jm{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []string{"first", "second"}},
	}})
	r.agent.Send("hi", nil)
	got := r.events.kinds()
	want := "error:Claude Code CLI ended with exit code 1: first, second"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("events: %v, want %q", got, want)
	}
	// No result at all: the stderr tail explains.
	r.play(fakeScript{Exit: 2, Stderr: "Not logged in"})
	r.agent.Retry()
	got = r.events.kinds()
	if got[len(got)-1] != "error:Claude Code CLI ended with exit code 2: Not logged in" {
		t.Fatalf("events: %v", got)
	}
	// A failed turn leaves the user's message; a clean exit without result is an error too.
	r.play(fakeScript{})
	r.agent.Retry()
	if got = r.events.kinds(); got[len(got)-1] != "error:Claude Code CLI ended with exit code 0." {
		t.Fatalf("events: %v", got)
	}
}

// ---- Codex -----------------------------------------------------------------------

func codexStream() []any {
	return []any{
		jm{"type": "thread.started", "thread_id": "thread-9"},
		jm{"type": "turn.started"},
		jm{"type": "item.started", "item": jm{"type": "reasoning"}},
		jm{"type": "item.completed", "item": jm{"type": "reasoning", "text": "hmm"}},
		jm{"type": "item.completed", "item": jm{"type": "agent_message", "text": "I will list the files."}},
		jm{"type": "item.completed", "item": jm{"type": "mcp_tool_call", "server": "chemotion", "tool": "list_files", "arguments": jm{}}},
		jm{"type": "item.completed", "item": jm{"type": "mcp_tool_call", "tool": "execute_python", "arguments": jm{"code": "1"}}},
		jm{"type": "item.completed", "item": jm{"type": "command_execution", "command": "ls"}},
		jm{"type": "item.completed", "item": jm{"type": "agent_message", "text": "All done."}},
		jm{"type": "turn.completed", "usage": jm{"input_tokens": 1}},
	}
}

func TestCodexTurn(t *testing.T) {
	r := newRig(t, "codex", func(o *Options) { o.Config.AIModel = "gpt-x"; o.Config.Agent = "codex" })
	r.play(fakeScript{Lines: codexStream()})
	r.agent.Send("List", nil)
	got := r.events.kinds()
	want := []string{"thinking", "tool:Listed the workspace", "tool:Used command_execution", "done"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events: %v", got)
	}
	msgs := r.agent.Messages()
	if msgs[2]["content"] != "I will list the files.\n\nAll done." {
		t.Fatalf("answer: %q", msgs[2]["content"])
	}
	if r.agent.Session() != "thread-9" {
		t.Fatalf("session %q", r.agent.Session())
	}
	argv := r.argv(1)
	if !reflect.DeepEqual(argv[:3], []string{"exec", "--json", "--skip-git-repo-check"}) || argv[len(argv)-1] != "-" {
		t.Fatalf("argv: %v", argv)
	}
	pairs := map[string]string{}
	for i := 3; i < len(argv)-1; i++ {
		if argv[i] == "-c" {
			k, v, _ := strings.Cut(argv[i+1], "=")
			pairs[k] = v
			i++
		}
	}
	checks := map[string]string{
		"sandbox_mode": `"read-only"`, "approval_policy": `"never"`, "web_search": `"disabled"`,
		"mcp_servers.chemotion.command":                     `"/path/to/bridge"`,
		"mcp_servers.chemotion.default_tools_approval_mode": `"approve"`,
		"mcp_servers.chemotion.tool_timeout_sec":            "86400",
		"mcp_servers.chemotion.startup_timeout_sec":         "300",
		"features.shell_tool":                               "false", "features.view_image": "false",
		"developer_instructions": `"You are the assistant {with braces}."`,
	}
	for k, v := range checks {
		if pairs[k] != v {
			t.Errorf("-c %s=%q, want %q", k, pairs[k], v)
		}
	}
	var args []string
	must(t, json.Unmarshal([]byte(pairs["mcp_servers.chemotion.args"]), &args))
	if len(args) != 2 || args[0] != "mcp-bridge" || !strings.HasSuffix(args[1], "session.json") {
		t.Errorf("bridge args: %v", args)
	}
	if !strings.Contains(strings.Join(argv, " "), "-m gpt-x") {
		t.Errorf("no model: %v", argv)
	}
	if r.stdin(1) != "List" {
		t.Errorf("stdin %q", r.stdin(1))
	}

	r.agent.Send("Again", nil)
	argv = r.argv(2)
	if !reflect.DeepEqual(argv[:4], []string{"exec", "resume", "--json", "--skip-git-repo-check"}) ||
		argv[len(argv)-2] != "thread-9" || argv[len(argv)-1] != "-" {
		t.Fatalf("resume argv: %v", argv)
	}
}

func TestCodexFailures(t *testing.T) {
	r := newRig(t, "codex", func(o *Options) { o.Config.Agent = "codex" })
	body := `{"error": {"message": "The model does not exist.", "type": "invalid_request"}}`
	r.play(fakeScript{Exit: 1, Lines: []any{
		jm{"type": "thread.started", "thread_id": "t"},
		jm{"type": "error", "message": "Reconnecting... 1/5"},
		jm{"type": "turn.failed", "error": jm{"message": body}},
	}})
	r.agent.Send("x", nil)
	got := r.events.kinds()
	if got[len(got)-1] != "error:Codex CLI ended with exit code 1: The model does not exist." {
		t.Fatalf("events: %v", got)
	}
	// A plain error event is the detail when nothing else says why.
	r.play(fakeScript{Exit: 1, Lines: []any{jm{"type": "error", "message": "stream disconnected"},
		jm{"type": "turn.failed", "error": jm{}}}})
	r.agent.Retry()
	got = r.events.kinds()
	if got[len(got)-1] != "error:Codex CLI ended with exit code 1: stream disconnected" {
		t.Fatalf("events: %v", got)
	}
}

// ---- restore, attachments, cancel -------------------------------------------------

func TestRestoreTranscript(t *testing.T) {
	r := newRig(t, "claude", nil)
	r.agent.Restore([]agent.Message{
		{"role": "system", "content": "old prompt"},
		{"role": "user", "content": "What is sample 5?"},
		{"role": "assistant", "content": "A sample."},
		{"role": "user", "content": []any{jm{"type": "text", "text": agent.ImagesNote}}},
		{"role": "tool", "content": "ignored"},
	}, nil, "")
	r.play(fakeScript{Lines: []any{jm{"type": "result", "subtype": "success"}}})
	r.agent.Send("And 6?", nil)
	want := ContextNote + "User: What is sample 5?\n\nAssistant: A sample.\n\n---\n\nAnd 6?"
	if r.stdin(1) != want {
		t.Fatalf("stdin: %q", r.stdin(1))
	}
	if strings.Contains(strings.Join(r.argv(1), " "), "--resume") {
		t.Fatal("resumed without a session")
	}
	// The CLI has it now: no transcript the next time.
	r.agent.Send("Next", nil)
	if r.stdin(2) != "Next" {
		t.Fatalf("stdin 2: %q", r.stdin(2))
	}
	if msgs := r.agent.Messages(); msgs[0]["content"] != "You are the assistant {with braces}." || len(msgs) != 7 {
		t.Fatalf("messages: %v", msgs)
	}
}

func TestRestoreSession(t *testing.T) {
	r := newRig(t, "claude", nil)
	r.agent.Restore([]agent.Message{{"role": "user", "content": "a"}, {"role": "assistant", "content": "b"}}, nil, "old-session")
	r.play(fakeScript{Lines: []any{jm{"type": "result", "subtype": "success"}}})
	r.agent.Send("c", nil)
	if !strings.Contains(strings.Join(r.argv(1), " "), "--resume old-session") || r.stdin(1) != "c" {
		t.Fatalf("argv %v stdin %q", r.argv(1), r.stdin(1))
	}
}

func TestAttachmentsAndSessionFile(t *testing.T) {
	r := newRig(t, "claude", func(o *Options) {
		v := false
		o.Vision = &v
		o.Config.DeveloperMode = true
	})
	attach := filepath.Join(t.TempDir(), "data.txt")
	must(t, os.WriteFile(attach, []byte("hello"), 0o644))
	r.play(fakeScript{Lines: []any{jm{"type": "result", "subtype": "success"}}})
	r.agent.SendMCPAdmin("/mcp add something", []string{attach, "/nonexistent/file"})
	real, _ := filepath.EvalSymlinks(attach)
	if !strings.Contains(r.stdin(1), "/mcp add something"+"\n\nAttached by the user") || !strings.Contains(r.stdin(1), "- "+real+" (") {
		t.Fatalf("stdin: %q", r.stdin(1))
	}
	if !reflect.DeepEqual(r.agent.Attachments(), []string{real}) || len(r.agent.Roots()) != 2 {
		t.Fatalf("attachments %v roots %v", r.agent.Attachments(), r.agent.Roots())
	}
	var s SessionFile
	must(t, json.Unmarshal([]byte(r.file("1-session.json")), &s))
	if !s.MCPAdmin || !s.Developer || s.Vision == nil || *s.Vision || len(s.Roots) != 2 || s.Roots[1] != real {
		t.Fatalf("session: %+v", s)
	}
	// The next plain message has no admin tools.
	r.agent.Send("plain", nil)
	must(t, json.Unmarshal([]byte(r.file("2-session.json")), &s))
	if s.MCPAdmin {
		t.Fatal("mcp_admin sticks")
	}
	// The auto-run mode of the next turn.
	r.agent.SetAutoRun("always")
	r.agent.Send("x", nil)
	must(t, json.Unmarshal([]byte(r.file("3-session.json")), &s))
	if s.AutoRun != "always" {
		t.Fatalf("auto_run %q", s.AutoRun)
	}
}

func TestCancelKillsTheCLI(t *testing.T) {
	r := newRig(t, "claude", nil)
	r.play(fakeScript{Lines: []any{jm{"type": "system", "session_id": "s"}}, Sleep: 60})
	done := make(chan struct{})
	started := time.Now()
	go func() { r.agent.Send("slow", nil); close(done) }()
	for r.agent.Session() == "" { // the fake printed its first line
		if time.Since(started) > 10*time.Second {
			t.Fatal("the CLI did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.agent.Cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Cancel did not end the turn")
	}
	if got := r.events.kinds(); !reflect.DeepEqual(got, []string{"stopped"}) {
		t.Fatalf("events: %v", got)
	}
	if !r.agent.Cancelled() || r.agent.Busy() {
		t.Fatal("state after cancel")
	}
	// The next turn starts fresh.
	r.play(fakeScript{Lines: []any{jm{"type": "result", "subtype": "success"}}})
	r.agent.Send("again", nil)
	if got := r.events.kinds(); got[len(got)-1] != "done" || r.agent.Cancelled() {
		t.Fatalf("events: %v", got)
	}
}

func TestCommandMissing(t *testing.T) {
	r := newRig(t, "claude", func(o *Options) { o.Config.AgentCommand = "definitely-not-installed-cli" })
	t.Setenv("HOME", t.TempDir())
	r.agent.Send("x", nil)
	got := r.events.kinds()
	if len(got) != 1 || !strings.HasPrefix(got[0], "error:Claude Code CLI: “definitely-not-installed-cli” was not found.") {
		t.Fatalf("events: %v", got)
	}
}

func TestCheckCommandAndModels(t *testing.T) {
	exe, _ := os.Executable()
	t.Setenv("FAKE_CLI", "claude")
	got, err := CheckCommand("claude", exe)
	if err != nil || got != exe+": fake-cli 1.2.3 (test)" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := CheckCommand("claude", "/nonexistent/claude"); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Fatalf("%v", err)
	}
	if CommandProblem(config.Config{Agent: "api"}) != "" || CommandProblem(config.Config{Agent: "codex", AgentCommand: exe}) != "" ||
		!strings.Contains(CommandProblem(config.Config{Agent: "codex", AgentCommand: "/nonexistent/codex"}), "Codex CLI") {
		t.Fatal("CommandProblem")
	}

	if !reflect.DeepEqual(CliModels("claude"), []string{"", "opus", "sonnet", "haiku"}) {
		t.Fatalf("%v", CliModels("claude"))
	}
	home := t.TempDir() // a temp copy, never the real ~/.codex
	t.Setenv("CODEX_HOME", home)
	if !reflect.DeepEqual(CliModels("codex"), []string{""}) {
		t.Fatalf("no cache: %v", CliModels("codex"))
	}
	cache := `{"models": [{"slug": "gpt-5.1", "visibility": "list"}, {"slug": "hidden-one", "visibility": "hide"},
	  {"slug": "gpt-5.1-mini", "visibility": "list"}, {"visibility": "list"}, 3]}`
	must(t, os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(cache), 0o600))
	if !reflect.DeepEqual(CliModels("codex"), []string{"", "gpt-5.1", "gpt-5.1-mini"}) {
		t.Fatalf("with cache: %v", CliModels("codex"))
	}
	must(t, os.WriteFile(filepath.Join(home, "models_cache.json"), []byte("{broken"), 0o600))
	if !reflect.DeepEqual(CliModels("codex"), []string{""}) {
		t.Fatalf("broken cache: %v", CliModels("codex"))
	}
}

func TestSessionFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	want := SessionFile{Address: "a", Token: "t", Session: "s", AutoRun: "off", Roots: []string{"/r"}, MCPAdmin: true, Model: "m"}
	must(t, WriteSession(path, want))
	// Windows has no POSIX modes (the user profile's ACLs protect the file there).
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	got, err := ReadSession(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := ReadSession(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("no error")
	}
}

// A Windows .cmd shim (npm) gets the system prompt in the first message, not as an argument: cmd.exe's
// 8191 character limit (cli_agent._instructions_in_prompt).
func TestCodexInstructionsInThePromptForACmdShim(t *testing.T) {
	goos = "windows"
	t.Cleanup(func() { goos = runtime.GOOS })
	for program, want := range map[string]bool{
		`C:\Users\me\AppData\Roaming\npm\codex.cmd`: true, `C:\x\codex.BAT`: true, `C:\x\codex.exe`: false, "/usr/bin/codex": false,
	} {
		if instructionsInPrompt(program) != want {
			t.Errorf("instructionsInPrompt(%q) != %v", program, want)
		}
	}
	r := newRig(t, "codex", func(o *Options) { o.Config.Agent = "codex" })
	folder := t.TempDir()
	cmdArgs, err := r.agent.command(r.agent.opts.Config, `C:\npm\codex.cmd`, folder)
	must(t, err)
	if strings.Contains(strings.Join(cmdArgs, "\n"), "developer_instructions") {
		t.Fatal("the instructions must not be an argument for a .cmd shim")
	}
	exeArgs, err := r.agent.command(r.agent.opts.Config, `C:\npm\codex.exe`, folder)
	must(t, err)
	if !strings.Contains(strings.Join(exeArgs, "\n"), "developer_instructions") {
		t.Fatal("an .exe gets them as an argument")
	}
	goos = "linux"
	if instructionsInPrompt(`x\codex.cmd`) {
		t.Fatal("Unix has no shims")
	}
}
