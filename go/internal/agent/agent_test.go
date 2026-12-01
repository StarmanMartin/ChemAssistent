package agent

// Ports of tests/test_agent.py (the loop part) onto fakeai, plus tests of what
// the loop adds in Go (MCP hub, lessons and bug handlers as functions).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// recorder collects the events and the execute calls (tests/test_agent.py Recorder).
type recorder struct {
	mu         sync.Mutex
	events     []event
	executions []execution
	answer     func() string
	agent      *Agent
}

type execution struct {
	purpose, code, target, tool, callID string
	ctx                                 context.Context
}

func (r *recorder) onEvent(kind string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event{kind, data})
}

func (r *recorder) Execute(ctx context.Context, purpose, code, target, tool string) string {
	callID := ""
	if r.agent != nil {
		callID = r.agent.CurrentCallID()
	}
	r.mu.Lock()
	r.executions = append(r.executions, execution{purpose, code, target, tool, callID, ctx})
	answer := r.answer
	r.mu.Unlock()
	if answer != nil {
		return answer()
	}
	return "Output:\n(nothing)"
}

func (r *recorder) text() string {
	var b strings.Builder
	for _, e := range r.snapshot() {
		if e.kind == "text" {
			b.WriteString(e.data.(string))
		}
	}
	return b.String()
}

func (r *recorder) snapshot() []event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]event(nil), r.events...)
}

func (r *recorder) kinds() []string {
	var kinds []string
	for _, e := range r.snapshot() {
		kinds = append(kinds, e.kind)
	}
	return kinds
}

func (r *recorder) last() event {
	events := r.snapshot()
	return events[len(events)-1]
}

func (r *recorder) has(kind string, data any) bool {
	for _, e := range r.snapshot() {
		if e.kind == kind && reflect.DeepEqual(e.data, data) {
			return true
		}
	}
	return false
}

// env is what the tests of the loop share: a fake AI, a workspace, a recorder.
type env struct {
	t         *testing.T
	ai        *fakeai.Server
	workspace string
	rec       *recorder
}

func newEnv(t *testing.T, script ...fakeai.Turn) *env {
	t.Helper()
	// Nothing may reach the real config, state or keyring.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ai := fakeai.New(script...)
	t.Cleanup(ai.Close)
	ws := filepath.Join(t.TempDir(), "workspace")
	mustWrite(t, filepath.Join(ws, "CHEMOTION_API.md"), "# API\nInstance.login(user, password)\n")
	mustWrite(t, filepath.Join(ws, "chemotionapi", "sample.py"), "class Sample:\n    def save(self):\n        pass\n")
	return &env{t: t, ai: ai, workspace: ws, rec: &recorder{}}
}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *env) agent(mutate ...func(*Options)) *Agent {
	e.t.Helper()
	o := Options{URL: e.ai.URL(), Token: "test-token", Model: "test-model", SystemPrompt: "You are ChemAssistent.",
		Execute: e.rec, OnEvent: e.rec.onEvent, Workspace: e.workspace}
	for _, m := range mutate {
		m(&o)
	}
	a := New(o)
	e.rec.agent = a
	return a
}

func toolMessages(a *Agent) []string {
	var out []string
	for _, m := range a.Messages() {
		if m["role"] == "tool" {
			out = append(out, m["content"].(string))
		}
	}
	return out
}

func roles(messages []Message) []string {
	var out []string
	for _, m := range messages {
		out = append(out, m["role"].(string))
	}
	return out
}

func toolNames(request map[string]any) []string {
	var names []string
	for _, tool := range request["tools"].([]any) {
		names = append(names, tool.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	return names
}

func sentMessages(request map[string]any) []map[string]any {
	var out []map[string]any
	for _, m := range request["messages"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

func contentOf(m map[string]any) string { s, _ := m["content"].(string); return s }

func call(name string, args any, id ...string) fakeai.Call {
	c := fakeai.Call{Name: name, Arguments: args}
	if len(id) > 0 {
		c.ID = id[0]
	}
	return c
}

func args(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func contains(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Fatalf("%q does not contain %q", text, part)
	}
}

func notContains(t *testing.T, text, part string) {
	t.Helper()
	if strings.Contains(text, part) {
		t.Fatalf("%q contains %q", text, part)
	}
}

// --- the plain answer --------------------------------------------------------
func TestStreamedAnswer(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Hello from the lab."})
	a := e.agent()

	a.Send("Hi", nil)

	eq(t, e.rec.text(), "Hello from the lab.")
	eq(t, e.rec.last().kind, "done")
	eq(t, a.Messages()[len(a.Messages())-1], Message{"role": "assistant", "content": "Hello from the lab."})
	request := e.ai.Requests()[0]
	eq(t, request["model"], "test-model")
	eq(t, request["stream"], true)
	messages := sentMessages(request)
	eq(t, messages[0], map[string]any{"role": "system", "content": "You are ChemAssistent."})
	eq(t, messages[1], map[string]any{"role": "user", "content": "Hi"})
	eq(t, toolNames(request), []string{"execute_python", "read_file", "grep", "list_files", "view_page", "save_lesson"})
	eq(t, e.ai.HeadersSeen()[0].Get("Authorization"), "Bearer test-token")
	eq(t, len(a.Usage()), 1)
}

func TestAnswerWithoutStreaming(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "One shot.", Plain: true})
	a := e.agent()
	a.Send("Hi", nil)
	eq(t, e.rec.text(), "One shot.")
	eq(t, e.rec.last().kind, "done")
}

func TestReasoningIsKeptAndSentBack(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Reasoning: "The user says hi.", Content: "Hello."}, fakeai.Turn{Content: "Again."})
	a := e.agent()

	a.Send("Hi", nil)
	contains(t, strings.Join(e.rec.kinds(), ","), "thinking")
	eq(t, a.Messages()[len(a.Messages())-1]["reasoning_content"], "The user says hi.")

	a.Send("Again?", nil)
	found := false
	for _, m := range sentMessages(e.ai.Requests()[1]) {
		if m["reasoning_content"] == "The user says hi." {
			found = true
		}
	}
	if !found {
		t.Fatal("reasoning not sent back")
	}
}

func TestSetModelSwitchesAndDropsReasoning(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Reasoning: "hmm", Content: "First."}, fakeai.Turn{Content: "Second."})
	a := e.agent()
	a.Send("Hi", nil)

	a.SetModel("other-model")
	a.Send("More", nil)

	request := e.ai.Requests()[1]
	eq(t, request["model"], "other-model")
	for _, m := range sentMessages(request) {
		if _, has := m["reasoning_content"]; has {
			t.Fatal("reasoning_content sent to another model")
		}
	}
	eq(t, a.Model(), "other-model")
	eq(t, a.Usage()[1]["model"], "other-model")
}

func TestThoughtSignatureIsSentBack(t *testing.T) {
	signature := map[string]any{"google": map[string]any{"thought_signature": "c2lnbmF0dXJl"}}
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "list_files", Arguments: args(), ExtraContent: signature}}},
		fakeai.Turn{Content: "Done."})
	a := e.agent()

	a.Send("What is there?", nil)

	var sent map[string]any
	for _, m := range sentMessages(e.ai.Requests()[1]) {
		if m["tool_calls"] != nil {
			sent = m
		}
	}
	eq(t, sent["tool_calls"].([]any)[0].(map[string]any)["extra_content"], signature)
	// Calls without one get no extra_content (other servers may refuse unknown fields).
	e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{call("list_files", args())}}, fakeai.Turn{Content: "Again."})
	a.Send("And now?", nil)
	var withCalls []map[string]any
	for _, m := range sentMessages(e.ai.Requests()[3]) {
		if m["tool_calls"] != nil {
			withCalls = append(withCalls, m)
		}
	}
	if _, has := withCalls[len(withCalls)-1]["tool_calls"].([]any)[0].(map[string]any)["extra_content"]; has {
		t.Fatal("extra_content invented")
	}
}

// --- the read-only tools -------------------------------------------------------
func TestReadFileRoundTrip(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{call("read_file", args("path", "CHEMOTION_API.md"))}},
		fakeai.Turn{Content: "The reference explains login()."})
	a := e.agent()

	a.Send("What does the reference say?", nil)

	if !e.rec.has("tool", "Read CHEMOTION_API.md") {
		t.Fatal(e.rec.snapshot())
	}
	contains(t, toolMessages(a)[0], "Instance.login(user, password)")
	if !contains2(roles(sentMessagesAsMessages(e.ai.Requests()[1])), "tool") {
		t.Fatal("tool result not sent back")
	}
	eq(t, e.rec.text(), "The reference explains login().")
}

func contains2(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func sentMessagesAsMessages(request map[string]any) []Message {
	var out []Message
	for _, m := range sentMessages(request) {
		out = append(out, m)
	}
	return out
}

func TestGrepAndListFiles(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{call("grep", args("pattern", "def save", "glob", "*.py")), call("list_files", args())}},
		fakeai.Turn{Content: "Found it."})
	a := e.agent()

	a.Send("Where is save()?", nil)

	results := toolMessages(a)
	contains(t, results[0], "chemotionapi/sample.py:2:")
	contains(t, results[1], "CHEMOTION_API.md")
	contains(t, results[1], "chemotionapi/")
}

func TestSavedConversationsAreReadableWhenAllowed(t *testing.T) {
	turns := []fakeai.Turn{{Content: "Last time: MS-17."}}
	e := newEnv(t)
	history := filepath.Join(t.TempDir(), "history")
	conversation := map[string]any{"id": "20261020-101500-abcdef", "title": "Samples of Main Test", "messages": []any{
		map[string]any{"role": "user", "content": "Which samples are in Main Test?"},
		map[string]any{"role": "assistant", "content": "MS-17 Benzene is the only one."}}}
	raw, _ := json.MarshalIndent(conversation, "", "  ")
	mustWrite(t, filepath.Join(history, "20261020-101500-abcdef.json"), string(raw))
	script := func() {
		e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{
			call("grep", args("pattern", `^  "title":`, "path", history)),
			call("read_file", args("path", filepath.Join(history, "20261020-101500-abcdef.json")))}}, turns[0])
	}
	script()
	a := e.agent(func(o *Options) { o.HistoryAccess, o.HistoryDir = true, history })

	a.Send("What did we find last week?", nil)

	results := toolMessages(a)
	contains(t, results[0], "Samples of Main Test")
	contains(t, results[1], "MS-17 Benzene")
	// The prompt says where they are and that they are read only on request.
	prompt := prompts.SystemPrompt(prompts.Options{Workspace: e.workspace, History: true, HistoryDir: history})
	contains(t, prompt, history)
	contains(t, prompt, "only when the user asks")

	// The default: the saved conversations are no root, and the prompt does not mention them.
	script()
	b := e.agent(func(o *Options) { o.HistoryDir = history })
	b.Send("What did we find last week?", nil)
	results = toolMessages(b)
	eq(t, len(results), 2)
	for _, r := range results {
		contains(t, r, "outside the workspace")
	}
	notContains(t, strings.Join(results, ""), "MS-17 Benzene")
	notContains(t, prompts.SystemPrompt(prompts.Options{Workspace: e.workspace, HistoryDir: history}), history)
}

func TestAttachmentsAreKeptApartFromTheAgentsOwnRoots(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Noted."})
	note := filepath.Join(t.TempDir(), "note.txt")
	mustWrite(t, note, "see MS-17")
	skills := filepath.Join(t.TempDir(), "skills")
	mustWrite(t, filepath.Join(skills, "jupyter-calculations", "SKILL.md"), "---\nname: jupyter-calculations\n---\n")
	exchange := filepath.Join(t.TempDir(), "exchange")
	a := e.agent(func(o *Options) {
		o.Exchange, o.SkillsDir, o.HistoryAccess, o.HistoryDir = exchange, skills, true, t.TempDir()
	})
	eq(t, len(a.Attachments()), 0)

	a.Send("Keep this", []string{note})

	eq(t, a.Attachments(), []string{resolvePath(note)})
	roots := a.Roots()
	for _, want := range []string{resolvePath(e.workspace), resolvePath(exchange), resolvePath(skills)} {
		if !contains2(roots, want) {
			t.Fatalf("%s not in %v", want, roots)
		}
	}
	e.ai.ScriptNext(fakeai.Turn{Content: "Back."})
	again := e.agent()
	messages := a.Messages()[1:]
	again.Restore(messages, []string{note, filepath.Join(filepath.Dir(note), "gone.txt")})
	eq(t, again.Attachments(), []string{resolvePath(note)}) // what exists; the rest of the roots are its own
}

func TestPathsOutsideTheWorkspaceAreRefused(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	mustWrite(t, outside, "password")
	e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{call("read_file", args("path", outside))}}, fakeai.Turn{Content: "I cannot read that."})
	a := e.agent()

	a.Send("Read my secret", nil)

	result := toolMessages(a)[0]
	contains(t, result, "outside the workspace")
	notContains(t, result, "password")
}

func TestAttachmentsBecomeReadable(t *testing.T) {
	e := newEnv(t)
	attachment := filepath.Join(t.TempDir(), "measurement.csv")
	mustWrite(t, attachment, "t,value\n1,2\n")
	e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{call("read_file", args("path", attachment))}}, fakeai.Turn{Content: "Two columns."})
	a := e.agent()

	a.Send("What is in this file?", []string{attachment})

	first := contentOf(sentMessages(e.ai.Requests()[0])[1])
	contains(t, first, strings.TrimSpace(tools.AttachmentNote))
	// The note names the resolved path (Python: Path.resolve(); on Windows the
	// long form, where t.TempDir() may give the 8.3 short one).
	resolved, err := filepath.EvalSymlinks(attachment)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, first, resolved)
	contains(t, toolMessages(a)[0], "t,value")
}

func TestUnknownToolAndBrokenArguments(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("delete_everything", args()), call("read_file", "{not json")}},
		fakeai.Turn{Content: "Sorry."})
	a := e.agent()

	a.Send("Do something odd", nil)

	results := toolMessages(a)
	contains(t, results[0], "There is no tool delete_everything")
	contains(t, results[1], "Invalid JSON arguments")
}

// --- execute_python -------------------------------------------------------------
func TestCurrentCallIDIsSetDuringTheExecuteCallback(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "result = 1"), "call_abc")}},
		fakeai.Turn{Content: "Done."})
	a := e.agent()
	eq(t, a.CurrentCallID(), "")

	a.Send("Go", nil)

	eq(t, e.rec.executions[0].callID, "call_abc")
	eq(t, a.CurrentCallID(), "")
}

func TestExecutePythonIsHandedToTheApp(t *testing.T) {
	code := "result = [c.label for c in instance.get_root_collection().children]"
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "List the collections", "code", code))}},
		fakeai.Turn{Content: "You have two collections."})
	answer := "Output:\n(nothing)\n\nresult:\n[\"A\", \"B\"]"
	e.rec.answer = func() string { return answer }
	a := e.agent()

	a.Send("Which collections do I have?", nil)

	eq(t, len(e.rec.executions), 1)
	ex := e.rec.executions[0]
	eq(t, ex.purpose, "List the collections")
	eq(t, ex.code, code)
	eq(t, ex.target, "chemotion")
	if ex.ctx == nil {
		t.Fatal("no context")
	}
	eq(t, toolMessages(a)[0], answer)
}

func TestEmptyCodeIsNotExecuted(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "nothing", "code", "   "))}},
		fakeai.Turn{Content: "I need code."})
	a := e.agent()
	a.Send("Run nothing", nil)
	eq(t, len(e.rec.executions), 0)
	eq(t, toolMessages(a)[0], "No code given.")
}

func TestToolDescriptionFollowsTheAutoRunMode(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "a"}, fakeai.Turn{Content: "b"})
	a := e.agent(func(o *Options) { o.AutoRun = "off" })

	a.Send("one", nil)
	a.SetAutoRun("always")
	a.Send("two", nil)

	description := func(request map[string]any) string {
		for _, tool := range request["tools"].([]any) {
			f := tool.(map[string]any)["function"].(map[string]any)
			if f["name"] == "execute_python" {
				return f["description"].(string)
			}
		}
		return ""
	}
	contains(t, description(e.ai.Requests()[0]), "must confirm it before it runs")
	contains(t, description(e.ai.Requests()[1]), "runs automatically")
}

// --- JupyterLab tools ------------------------------------------------------------
func TestJupyterToolsOnlyWithAnExchangeFolder(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{
		call("execute_jupyter", args("purpose", "Plot", "code", "print(1)")),
		call("start_jupyter_job", args("purpose", "DFT", "code", "print(2)")),
		call("jupyter_jobs", args())}}, fakeai.Turn{Content: "Started."})
	var names []string
	for _, tool := range tools.BuildTools(tools.Options{Mode: "off", Vision: true}) {
		names = append(names, tools.ToolName(tool))
	}
	eq(t, names, []string{"execute_python", "read_file", "grep", "list_files", "view_page", "save_lesson"})

	skills := filepath.Join(t.TempDir(), "skills")
	mustWrite(t, filepath.Join(skills, "jupyter-calculations", "SKILL.md"), "x")
	exchange := filepath.Join(t.TempDir(), "exchange", "conversation")
	jobsText := "- job-abc (A long run): running (5 min)"
	a := e.agent(func(o *Options) {
		o.Exchange, o.SkillsDir, o.Jobs = exchange, skills, func() string { return jobsText }
	})

	a.Send("Analyse this", nil)

	var targets []string
	for _, ex := range e.rec.executions {
		targets = append(targets, ex.target)
	}
	eq(t, targets, []string{"jupyter", "job"})
	eq(t, toolMessages(a)[2], jobsText)
	if !e.rec.has("tool", "Checked the background jobs") {
		t.Fatal(e.rec.snapshot())
	}
	if !contains2(a.Roots(), resolvePath(exchange)) || !contains2(a.Roots(), resolvePath(skills)) {
		t.Fatal(a.Roots())
	}
	eq(t, toolNames(e.ai.Requests()[0])[:4], []string{"execute_python", "execute_jupyter", "start_jupyter_job", "jupyter_jobs"})
}

func TestJupyterToolsAreRefusedWithoutJupyter(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_jupyter", args("purpose", "Plot", "code", "print(1)"))}},
		fakeai.Turn{Content: "No JupyterLab."})
	a := e.agent()
	a.Send("Plot something", nil)
	eq(t, len(e.rec.executions), 0)
	contains(t, toolMessages(a)[0], "There is no tool execute_jupyter")
}

// --- errors, retry, cancel, limits ------------------------------------------------
func TestHTTPErrorThenRetry(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Status: 503, Message: "model is overloaded"})
	a := e.agent()

	a.Send("Hi", nil)

	eq(t, e.rec.last().kind, "error")
	contains(t, e.rec.last().data.(string), "model is overloaded")

	e.ai.ScriptNext(fakeai.Turn{Content: "Now it works."})
	a.Retry()

	eq(t, e.rec.last().kind, "done")
	eq(t, e.rec.text(), "Now it works.")
	// Retry does not add a second user message.
	eq(t, roles(a.Messages()), []string{"system", "user", "assistant"})
	if a.Busy() {
		t.Fatal("still busy")
	}
}

func TestErrorInsideTheStream(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Error: map[string]any{"message": "context length exceeded"}})
	a := e.agent()
	a.Send("Hi", nil)
	eq(t, e.rec.last().kind, "error")
	contains(t, e.rec.last().data.(string), "context length exceeded")
}

func TestUnauthorizedMentionsTheToken(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Status: 401, Message: "no key"})
	a := e.agent()
	a.Send("Hi", nil)
	contains(t, e.rec.last().data.(string), "check the AI token in the settings")
}

func TestCancelWhileTheAnswerStreams(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, fakeai.Turn{Content: "This answer is interrupted.", Delay: gate})
	a := e.agent()
	done := make(chan struct{})
	go func() { a.Send("Hi", nil); close(done) }()

	if !e.ai.WaitSending(10 * time.Second) {
		t.Fatal("the stream did not start")
	}
	a.Cancel()
	close(gate)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Send did not return")
	}

	eq(t, e.rec.last().kind, "stopped")
	if a.Busy() || !a.Cancelled() {
		t.Fatal("state after cancel")
	}
}

func TestCancelledToolCallsAreAnswered(t *testing.T) {
	// Every tool call needs an answer, or the next request is refused.
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{
		call("execute_python", args("purpose", "p", "code", "result = 1")),
		call("read_file", args("path", "CHEMOTION_API.md"))}})
	var a *Agent
	e.rec.answer = func() string { a.Cancel(); return "Not run." }
	a = e.agent()

	a.Send("Hi", nil)

	eq(t, e.rec.last().kind, "stopped")
	var calls, answered []string
	for _, m := range a.Messages() {
		for _, c := range toolCallsOf(m) {
			calls = append(calls, c["id"].(string))
		}
		if m["role"] == "tool" {
			answered = append(answered, m["tool_call_id"].(string))
		}
	}
	eq(t, len(calls), 2)
	eq(t, answered, calls)
	eq(t, toolMessages(a), []string{"Not run.", "Not run: the user stopped the assistant."})
}

func TestStopsAfterMaxRounds(t *testing.T) {
	var turns []fakeai.Turn
	for range 5 {
		turns = append(turns, fakeai.Turn{ToolCalls: []fakeai.Call{call("list_files", args())}})
	}
	e := newEnv(t, turns...)
	a := e.agent(func(o *Options) { o.MaxRounds = 3 })

	a.Send("Loop forever", nil)

	eq(t, e.rec.last().kind, "error")
	contains(t, e.rec.last().data.(string), "Stopped after 3 tool rounds")
	messages := a.Messages()
	eq(t, messages[len(messages)-1], Message{"role": "user", "content": tools.StoppedNote})
	eq(t, len(e.ai.Requests()), 3)
}

func TestUnreachableEndpoint(t *testing.T) {
	e := newEnv(t)
	a := e.agent(func(o *Options) { o.URL = "http://127.0.0.1:1/v1" })
	a.Send("Hi", nil)
	eq(t, e.rec.last().kind, "error")
	contains(t, e.rec.last().data.(string), "Cannot reach")
}

// --- restore -------------------------------------------------------------------------
func TestRestoreContinuesASavedConversation(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Carrying on."})
	attachment := filepath.Join(t.TempDir(), "old.csv")
	mustWrite(t, attachment, "a,b\n")
	// As history.Load decodes it: []any of map[string]any.
	var saved []Message
	raw := `[{"role":"system","content":"an older system prompt"},{"role":"user","content":"Earlier question"},
	  {"role":"assistant","content":null,"tool_calls":[{"id":"call_7","type":"function","function":{"name":"execute_python","arguments":"{}"}}]}]`
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatal(err)
	}
	saved = ToMessages(decoded)
	a := e.agent()

	a.Restore(saved, []string{attachment, filepath.Join(filepath.Dir(attachment), "gone.csv")})
	a.Send("And now?", nil)

	messages := a.Messages()
	eq(t, messages[0]["content"], "You are ChemAssistent.")
	answered := false
	for _, m := range messages {
		if m["content"] == "an older system prompt" {
			t.Fatal("old system prompt kept")
		}
		if m["tool_call_id"] == "call_7" {
			answered = true
		}
	}
	if !answered {
		t.Fatal("the open tool call was not answered")
	}
	if !contains2(a.Roots(), resolvePath(attachment)) {
		t.Fatal(a.Roots())
	}
	for _, r := range a.Roots() {
		notContains(t, r, "gone.csv")
	}
}

// --- list_models and model_infos (the client part is in client_test.go) --------------
func TestListModelsSortsAndDropsHidden(t *testing.T) {
	e := newEnv(t)
	e.ai.Models = []map[string]any{{"id": "zeta"}, {"id": "alpha"},
		{"id": "embedding", "info": map[string]any{"meta": map[string]any{"hidden": true}}}, {"no_id": true}}
	ids, err := ListModels(context.Background(), e.ai.URL(), "test-token")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids, []string{"alpha", "zeta"})
}

func TestListModelsDropsGeminisPrefix(t *testing.T) {
	e := newEnv(t)
	e.ai.Models = []map[string]any{{"id": "models/gemini-flash"}, {"id": "models/gemini-pro"}}
	ids, _ := ListModels(context.Background(), e.ai.URL(), "")
	eq(t, ids, []string{"gemini-flash", "gemini-pro"})
}

func TestListModelsReportsErrors(t *testing.T) {
	if _, err := ListModels(context.Background(), "http://127.0.0.1:1/v1", ""); err == nil {
		t.Fatal("no error")
	}
}

func TestModelInfosReadsTheVisionCapability(t *testing.T) {
	e := newEnv(t)
	caps := func(c any, hidden bool) map[string]any {
		meta := map[string]any{"capabilities": c}
		if hidden {
			meta["hidden"] = true
		}
		return map[string]any{"meta": meta}
	}
	e.ai.Models = []map[string]any{
		{"id": "glm", "info": caps(map[string]any{"vision": true}, false)},
		{"id": "deepseek", "info": caps(map[string]any{"vision": false, "file_upload": true}, false)},
		{"id": "plain"},
		{"id": "odd", "info": caps("yes", false)},
		{"id": "hidden", "info": caps(map[string]any{"vision": true}, true)},
	}
	infos, err := ModelInfos(context.Background(), e.ai.URL(), "")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(infos), 4)
	if infos["glm"].Vision == nil || !*infos["glm"].Vision || infos["deepseek"].Vision == nil || *infos["deepseek"].Vision ||
		infos["plain"].Vision != nil || infos["odd"].Vision != nil {
		t.Fatalf("%+v", infos)
	}
	if _, has := infos["hidden"]; has {
		t.Fatal("hidden model listed")
	}
}

// --- PDFs through the agent ------------------------------------------------------------
func writePaper(t *testing.T, pages ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(path, makeTestPDF(pages...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadFilePDFThroughTheAgent(t *testing.T) {
	e := newEnv(t)
	paper := writePaper(t, "Compound 8a: C12H10O2, m/z 186")
	e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{call("read_file", args("path", paper))}}, fakeai.Turn{Content: "8a is C12H10O2."})
	a := e.agent()
	a.Send("What is 8a?", []string{paper})
	contains(t, toolMessages(a)[0], "Compound 8a: C12H10O2, m/z 186")
}

// --- vision, view_page -------------------------------------------------------------------
func TestAgentVisionSetting(t *testing.T) {
	e := newEnv(t)
	a := e.agent()
	if a.Vision() != nil {
		t.Fatal("vision known")
	}
	off := false
	a.SetVision(&off)
	if a.Vision() == nil || *a.Vision() {
		t.Fatal("vision not off")
	}
}

func TestViewPageIsOfferedUnlessTheModelTakesNoImages(t *testing.T) {
	e := newEnv(t)
	has := func(a *Agent) bool {
		for _, tool := range a.ToolDefinitions() {
			if tools.ToolName(tool) == "view_page" {
				return true
			}
		}
		return false
	}
	on, off := true, false
	if !has(e.agent()) || !has(e.agent(func(o *Options) { o.Vision = &on })) {
		t.Fatal("view_page missing")
	}
	a := e.agent(func(o *Options) { o.Vision = &off })
	if has(a) {
		t.Fatal("view_page offered")
	}
	a.SetVision(nil)
	if !has(a) {
		t.Fatal("view_page missing after SetVision(nil)")
	}
	a.SetAutoRun("always")
	if !has(a) {
		t.Fatal("view_page lost with the auto-run mode")
	}
	eq(t, tools.ToolSummary("view_page", args("path", "/a/x.pdf", "page", 3, "region", "top")), "Looked at page 3 of x.pdf (top)")
	eq(t, tools.ToolSummary("view_page", args("path", "/a/s.png")), "Looked at s.png")
}

func view(paper string, page int, region, id string) fakeai.Call {
	a := args("path", paper, "page", page)
	if region != "" {
		a["region"] = region
	}
	return call("view_page", a, id)
}

func eightPages(t *testing.T) string {
	var pages []string
	for n := 1; n <= 8; n++ {
		pages = append(pages, "Page "+string(rune('0'+n)))
	}
	return writePaper(t, pages...)
}

func imageParts(messages []map[string]any) []map[string]any {
	var out []map[string]any
	for _, m := range messages {
		if parts, ok := m["content"].([]any); ok {
			for _, p := range parts {
				if part := p.(map[string]any); part["type"] == "image_url" {
					out = append(out, part)
				}
			}
		}
	}
	return out
}

func agentImageParts(a *Agent) []Message {
	var out []Message
	for _, m := range a.Messages() {
		if parts, ok := partList(m["content"]); ok {
			for _, p := range parts {
				if part := asMap(p); part["type"] == "image_url" {
					out = append(out, part)
				}
			}
		}
	}
	return out
}

func TestViewPageImagesFollowTheToolAnswers(t *testing.T) {
	paper := eightPages(t)
	shown := resolvePath(paper)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "c1"), view(paper, 2, "top", "c2"),
		call("read_file", args("path", paper), "c3")}}, fakeai.Turn{Content: "Scheme 1 shows 8a."})
	a := e.agent()

	a.Send("Draw 8a from the paper", []string{paper})

	sent := sentMessages(e.ai.Requests()[1])
	var rs []string
	for _, m := range sent {
		rs = append(rs, m["role"].(string))
	}
	eq(t, rs[len(rs)-5:], []string{"assistant", "tool", "tool", "tool", "user"}) // the tool answers stay together
	images := sent[len(sent)-1]["content"].([]any)
	eq(t, images[0], map[string]any{"type": "text", "text": tools.ImagesNote})
	eq(t, images[1].(map[string]any)["text"], "The image of page 1 of "+shown+":")
	contains(t, images[2].(map[string]any)["image_url"].(map[string]any)["url"].(string), "data:image/png;base64,iVBOR")
	eq(t, images[3].(map[string]any)["text"], "The image of page 2 of "+shown+" (top):")
	for _, p := range images {
		if _, has := p.(map[string]any)["_source"]; has {
			t.Fatal("_source sent")
		}
	}
	if !strings.HasPrefix(contentOf(sent[len(sent)-4]), "Page 1 of 8 of ") {
		t.Fatal(contentOf(sent[len(sent)-4]))
	}
	var summaries []string
	var first map[string]any
	for _, ev := range e.rec.snapshot() {
		if ev.kind == "image" {
			item := ev.data.(map[string]any)
			summaries = append(summaries, item["summary"].(string))
			if first == nil {
				first = item
			}
		}
	}
	eq(t, summaries, []string{"Looked at page 1 of paper.pdf", "Looked at page 2 of paper.pdf (top)"})
	if !strings.HasPrefix(string(first["data"].([]byte)), "\x89PNG") || first["path"] != shown || first["mime"] != "image/png" {
		t.Fatalf("%v", first)
	}
	// Kept with its source for pruning and the history.
	source := asMap(agentImageParts(a)[1]["_source"])
	eq(t, pyStr(source["page"]), "2")
	eq(t, source["path"], shown)
	eq(t, source["region"], "top")
	messages := a.Messages()
	if !strings.HasPrefix(MessageText(messages[len(messages)-2]["content"]), ImagesNote) {
		t.Fatal("images message is not before the answer")
	}
}

func TestOnlyTheNewestImagesAreSent(t *testing.T) {
	paper := eightPages(t)
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", ""), view(paper, 2, "", ""), view(paper, 3, "", "")}},
		fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 4, "", ""), view(paper, 5, "", ""), view(paper, 6, "", ""), view(paper, 7, "", ""), view(paper, 8, "", "")}},
		fakeai.Turn{Content: "Done."})
	a := e.agent()

	a.Send("Look at every page", []string{paper})

	eq(t, len(imageParts(sentMessages(e.ai.Requests()[1]))), 3)
	last := sentMessages(e.ai.Requests()[2])
	eq(t, len(imageParts(last)), MaxInlineImages)
	// The fifth view_page of one round is refused; pages 1-3 became text notes.
	contains(t, contentOf(last[len(last)-2]), "at most 4 images per step")
	var round map[string]any
	for _, m := range last {
		if strings.HasPrefix(MessageText(m["content"]), ImagesNote) {
			round = m
			break
		}
	}
	text, isString := round["content"].(string) // all its images pruned: sent as text
	if !isString {
		t.Fatalf("%v", round["content"])
	}
	contains(t, text, "[The image of page 1 of "+resolvePath(paper)+" was shown here; call view_page again to see it.]")
}

func TestImagesRefusedByTheModel(t *testing.T) {
	paper := eightPages(t)
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "")}},
		fakeai.Turn{Status: 400, Message: "litellm.BadRequestError: deepseek-v4-flash is not a multimodal model"},
		fakeai.Turn{Content: "From the text alone: 8a."})
	a := e.agent()

	a.Send("What is 8a?", []string{paper})

	eq(t, e.rec.text(), "From the text alone: 8a.")
	if !e.rec.has("warning", "This model cannot see images; view_page is off for this conversation.") {
		t.Fatal(e.rec.snapshot())
	}
	retried := e.ai.Requests()[2]
	eq(t, len(imageParts(sentMessages(retried))), 0)
	msgs := sentMessages(retried)
	contains(t, MessageText(msgs[len(msgs)-1]["content"]), "this model cannot see images")
	if contains2(toolNames(retried), "view_page") {
		t.Fatal("view_page offered after the refusal")
	}
	if a.Vision() == nil || *a.Vision() {
		t.Fatal("vision not off")
	}
}

func TestOtherErrorsWithImagesStayErrors(t *testing.T) {
	paper := eightPages(t)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "")}}, fakeai.Turn{Status: 500, Message: "overloaded"})
	a := e.agent()

	a.Send("What is 8a?", []string{paper})

	eq(t, e.rec.last().kind, "error")
	if a.Vision() != nil {
		t.Fatal("vision changed")
	}
	if len(agentImageParts(a)) == 0 { // kept for Retry
		t.Fatal("images dropped")
	}
}

func TestNoImagesForAModelWithoutVision(t *testing.T) {
	paper := eightPages(t)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "")}}, fakeai.Turn{Content: "Seen."}, fakeai.Turn{Content: "Text only."})
	a := e.agent()
	a.Send("Look", []string{paper})
	off := false
	a.SetVision(&off) // switched to a model without vision

	a.Send("And now?", nil)

	eq(t, len(imageParts(sentMessages(e.ai.Requests()[2]))), 0)
}

func TestMessageTextAndWithoutImages(t *testing.T) {
	content := []any{Message{"type": "text", "text": "a"}, Message{"type": "image_url", "image_url": Message{"url": "data:x"},
		"_source": Message{"path": "/p.pdf", "page": 2, "region": "full"}}}
	eq(t, MessageText(content), "a")
	eq(t, MessageText("plain"), "plain")
	eq(t, MessageText(nil), "")
	stripped := WithoutImages([]Message{{"role": "user", "content": content}, {"role": "user", "content": "x"}}, "")
	eq(t, stripped[0]["content"], "a\n[The image of page 2 of /p.pdf was shown here; call view_page again to see it.]")
	eq(t, content[1].(Message)["type"], "image_url") // the original is unchanged
	if HasImages(stripped) {
		t.Fatal("images left")
	}
}

func TestASavedConversationKeepsNoImages(t *testing.T) {
	// The app saves WithoutImages(messages[1:]); Restore gets text notes. (The
	// CLI agent part of the Python test has no Go counterpart yet.)
	paper := eightPages(t)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "")}}, fakeai.Turn{Content: "Seen."}, fakeai.Turn{Content: "Again."})
	a := e.agent()
	a.Send("Look", []string{paper})
	raw, err := json.Marshal(WithoutImages(a.Messages()[1:], ""))
	if err != nil {
		t.Fatal(err)
	}
	notContains(t, string(raw), "base64")
	var decoded any
	json.Unmarshal(raw, &decoded)
	saved := ToMessages(decoded)
	note := saved[len(saved)-2]["content"].(string)
	if !strings.HasPrefix(note, tools.ImagesNote) || !strings.Contains(note, "was shown here; call view_page again") {
		t.Fatal(note)
	}

	restored := e.agent()
	restored.Restore(saved, []string{paper})
	restored.Send("And now?", nil)
	reqs := e.ai.Requests()
	eq(t, len(imageParts(sentMessages(reqs[len(reqs)-1]))), 0)
}

func TestPrunedMessagesAreSentAsText(t *testing.T) {
	paper := eightPages(t)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "")}}, fakeai.Turn{Content: "Seen."}, fakeai.Turn{Content: "Fine."})
	a := e.agent()
	a.Send("Look", []string{paper})
	off := false
	a.SetVision(&off)
	a.Send("More", nil)
	reqs := e.ai.Requests()
	var images []map[string]any
	for _, m := range sentMessages(reqs[len(reqs)-1]) {
		if strings.HasPrefix(MessageText(m["content"]), ImagesNote) {
			images = append(images, m)
		}
	}
	eq(t, len(images), 1)
	if _, isString := images[0]["content"].(string); !isString {
		t.Fatal("not a string")
	}
}

func TestAStoppedRoundSendsNoImages(t *testing.T) {
	// Stopped while a card waits: the round's images are dropped, the tool calls
	// are answered and stay right after their assistant message.
	paper := eightPages(t)
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 1, "", "c1"),
		call("execute_python", args("purpose", "p", "code", "x = 1"), "c2"), view(paper, 2, "", "c3")}},
		fakeai.Turn{Content: "Next."})
	var a *Agent
	e.rec.answer = func() string { a.Cancel(); return "Not run." }
	a = e.agent()

	a.Send("Look", []string{paper})

	eq(t, e.rec.last().kind, "stopped")
	eq(t, len(agentImageParts(a)), 0)
	a.mu.Lock()
	pending := len(a.pending)
	a.mu.Unlock()
	eq(t, pending, 0)
	messages := a.Messages()
	eq(t, roles(messages)[len(messages)-4:], []string{"assistant", "tool", "tool", "tool"})
	e.rec.answer = nil
	a.Send("Go on", nil)
	if !strings.HasSuffix(e.rec.text(), "Next.") {
		t.Fatal(e.rec.text())
	}
}

func TestAFailedViewPageQueuesNothing(t *testing.T) {
	paper := eightPages(t)
	// An absolute path outside every root, on Linux and Windows alike.
	outside := filepath.Join(t.TempDir(), "hostname")
	mustWrite(t, outside, "x\n")
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{view(paper, 99, "", ""), call("view_page", args("path", outside))}},
		fakeai.Turn{Content: "That page does not exist."})
	a := e.agent()

	a.Send("Look at page 99", []string{paper})

	answers := toolMessages(a)
	eq(t, answers[0], "Error: paper.pdf has 8 pages; page 99 does not exist.")
	shown, err := filepath.EvalSymlinks(outside) // the error names the resolved path
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(answers[1], "Error: "+shown+" is outside the workspace") {
		t.Fatal(answers[1])
	}
	eq(t, len(agentImageParts(a)), 0)
	notContains(t, strings.Join(e.rec.kinds(), ","), "image")
}

// --- what the loop adds in Go ---------------------------------------------------------------
func TestLessonReminderAfterAFixedFailure(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "x"))}},
		fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "y"))}},
		fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "z"))}},
		fakeai.Turn{Content: "ok"})
	answers := []string{tools.FailedText + " boom", tools.RanText + " fine", tools.RanText + " again"}
	e.rec.answer = func() string { a := answers[0]; answers = answers[1:]; return a }
	a := e.agent()

	a.Send("go", nil)

	results := toolMessages(a)
	notContains(t, results[0], tools.LessonReminder)
	contains(t, results[1], tools.LessonReminder)
	notContains(t, results[2], tools.LessonReminder) // one reminder per fixed failure

	// Headless: never.
	e2 := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "x"))}},
		fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "y"))}},
		fakeai.Turn{Content: "ok"})
	answers = []string{tools.FailedText + " boom", tools.RanText + " fine"}
	e2.rec.answer = e.rec.answer
	b := e2.agent(func(o *Options) { o.Headless = true })
	b.Send("go", nil)
	notContains(t, toolMessages(b)[1], tools.LessonReminder)
}

func TestSaveLessonAndReportAPIBugHandlers(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{
			call("save_lesson", args("key", "k", "topic", "t", "text", "x")),
			call("save_lesson", args("key", "k2")),
			call("report_api_bug", args("title", "T", "description", "D"))}},
		fakeai.Turn{Content: "ok"})
	var origin string
	a := e.agent(func(o *Options) {
		o.Developer, o.ReportOrigin = true, "eval"
		o.Lessons = func(a map[string]any) string {
			if a["key"] == "k" {
				return "Lesson saved."
			}
			return "Refused: no text."
		}
		o.ReportAPIBug = func(a map[string]any, orig string) string { origin = orig; return "Issue " + a["title"].(string) }
	})
	a.Send("go", nil)
	eq(t, toolMessages(a), []string{"Lesson saved.", "Refused: no text.", "Issue T"})
	eq(t, origin, "eval")
	var summaries []string
	for _, ev := range e.rec.snapshot() {
		if ev.kind == "tool" {
			summaries = append(summaries, ev.data.(string))
		}
	}
	eq(t, len(summaries), 2) // the refusal stays out of the chat
	contains(t, strings.Join(e.rec.kinds(), ","), "done")

	// Not offered without developer mode / headless: unknown tools.
	e3 := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("report_api_bug", args("title", "T")), call("save_lesson", args("key", "k"))}},
		fakeai.Turn{Content: "ok"})
	c := e3.agent(func(o *Options) {
		o.Headless = true
		o.ReportAPIBug = func(map[string]any, string) string { return "reported" }
		o.Lessons = func(map[string]any) string { return "Lesson saved." }
	})
	c.Send("go", nil)
	for _, r := range toolMessages(c) {
		contains(t, r, "There is no tool")
	}
}

// fakeHub is a scripted MCP hub.
type fakeHub struct {
	waiting  bool
	problems []string
	started  int
}

func (h *fakeHub) Waiting() bool { return h.waiting }
func (h *fakeHub) Start(ctx context.Context) []string {
	h.started++
	h.waiting = false
	return h.problems
}
func (h *fakeHub) OpenAITools() []map[string]any {
	return []map[string]any{{"type": "function", "function": map[string]any{"name": "mcp__files__read", "description": "d",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}}
}
func (h *fakeHub) Has(name string) bool { return name == "mcp__files__read" }
func (h *fakeHub) Describe() string     { return "- files: running" }

func TestMCPTools(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{
			call("mcp__files__read", `{"path": "ä", "b": 1}`),
			call("list_mcp_servers", args()),
			call("add_mcp_server", `{"name": "x", "command": "npx", "env": {"B": "1", "A": "2"}, "extra": 1}`),
			call("remove_mcp_server", args("name", "ü"))}},
		fakeai.Turn{Content: "ok"})
	hub := &fakeHub{waiting: true, problems: []string{"server y failed"}}
	a := e.agent(func(o *Options) { o.MCP = hub })

	a.SendMCPAdmin("/mcp do things", nil)

	eq(t, hub.started, 1)
	eq(t, e.rec.kinds()[:2], []string{"status", "warning"})
	if !e.rec.has("warning", "server y failed") {
		t.Fatal(e.rec.snapshot())
	}
	names := toolNames(e.ai.Requests()[0])
	eq(t, names[len(names)-4:], []string{"mcp__files__read", "list_mcp_servers", "add_mcp_server", "remove_mcp_server"})
	var got [][3]string
	for _, ex := range e.rec.executions {
		got = append(got, [3]string{ex.target, ex.tool, ex.code})
	}
	eq(t, len(got), 3)
	eq(t, got[0][0], "mcp")
	eq(t, got[0][1], "mcp__files__read")
	eq(t, got[0][2], "{\n  \"path\": \"ä\",\n  \"b\": 1\n}") // key order kept, no ASCII escaping
	eq(t, got[1][0], "mcp-add")
	eq(t, got[1][2], tools.MCPServerEntryJSON(`{"name": "x", "command": "npx", "env": {"B": "1", "A": "2"}, "extra": 1}`))
	eq(t, got[2], [3]string{"mcp-remove", "", "{\"name\": \"\\u00fc\"}"})
	contains(t, toolMessages(a)[1], "- files: running")

	// A turn without /mcp: no admin tools, and a hint when the model calls one anyway.
	e.ai.ScriptNext(fakeai.Turn{ToolCalls: []fakeai.Call{call("add_mcp_server", args("name", "x"))}}, fakeai.Turn{Content: "ok"})
	a.Send("normal", nil)
	reqs := e.ai.Requests()
	notContains(t, strings.Join(toolNames(reqs[2]), ","), "add_mcp_server")
	results := toolMessages(a)
	contains(t, results[len(results)-1], "only be added or removed in a turn whose message starts with /mcp")
	eq(t, hub.started, 1) // not waiting any more
}

func TestPanicInAnExecutorBecomesAnError(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "x"))}})
	e.rec.answer = func() string { panic("boom") }
	a := e.agent()
	a.Send("go", nil)
	eq(t, e.rec.last().kind, "error")
	contains(t, e.rec.last().data.(string), "boom")
	if a.Busy() {
		t.Fatal("still busy")
	}
	eq(t, toolMessages(a), []string{"Not run: the user stopped the assistant."})
}

func TestUsageEntriesAndExtraBody(t *testing.T) {
	e := newEnv(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{call("list_files", args())}, Usage: map[string]any{"prompt_tokens": 10, "completion_tokens": 2}},
		fakeai.Turn{Content: "ok", Usage: map[string]any{"prompt_tokens": 20, "completion_tokens": 3}})
	a := e.agent(func(o *Options) { o.ExtraBody = map[string]any{"cache": map[string]any{"no-cache": true}} })
	a.Send("go", nil)
	usage := a.Usage()
	eq(t, len(usage), 2)
	eq(t, usage[1]["input_tokens"], int64(20))
	total := UsageTotal(usage)
	eq(t, total["requests"], 2)
	eq(t, total["output_tokens"], int64(5))
	eq(t, e.ai.Requests()[0]["cache"], map[string]any{"no-cache": true})
}
