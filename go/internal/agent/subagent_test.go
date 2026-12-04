package agent

// G14 tests: delegate_task. Several agents talk to one fake endpoint at once, so the scripted queue of
// fakeai (answers in arrival order) would be a race: routedAI picks every answer from the request itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

type routedAI struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []map[string]any
}

func newRoutedAI(t *testing.T, pick func(body map[string]any) fakeai.Turn) *routedAI {
	t.Helper()
	r := &routedAI{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		r.mu.Lock()
		r.requests = append(r.requests, body)
		r.mu.Unlock()
		turn := pick(body)
		if turn.Status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(turn.Status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": turn.Message}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, c := range fakeai.TurnChunks(turn) {
			raw, _ := json.Marshal(c)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if options, _ := body["stream_options"].(map[string]any); options["include_usage"] == true {
			raw, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *routedAI) URL() string { return r.srv.URL + "/v1" }

func (r *routedAI) all() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.requests...)
}

func systemOf(body map[string]any) string {
	return contentOf(sentMessages(body)[0])
}

func lastOf(body map[string]any) map[string]any {
	m := sentMessages(body)
	return m[len(m)-1]
}

func isChild(body map[string]any) bool { return strings.HasPrefix(systemOf(body), "CHILD") }

// childTask is the task text of a child request (its first user message, before "Context:").
func childTask(body map[string]any) string {
	for _, m := range sentMessages(body) {
		if m["role"] == "user" {
			return strings.SplitN(contentOf(m), "\n\nContext:", 2)[0]
		}
	}
	return ""
}

// gate is an executor that blocks every call until `want` calls are inside, tracks how many run at
// once, and records CallFrom of each.
type gate struct {
	want     int32
	entered  atomic.Int32
	current  atomic.Int32
	max      atomic.Int32
	all      chan struct{} // closed when `want` calls are inside
	release  chan struct{} // closed to let them go; nil = go as soon as `all` is closed
	once     sync.Once
	mu       sync.Mutex
	froms    []gateCall
	byCancel atomic.Int32
}

type gateCall struct {
	id   string
	sub  *Subagent
	code string
}

func newGate(want int) *gate { return &gate{want: int32(want), all: make(chan struct{})} }

func (g *gate) Execute(ctx context.Context, purpose, code, target, tool string) string {
	id, sub := CallFrom(ctx)
	g.mu.Lock()
	g.froms = append(g.froms, gateCall{id, sub, code})
	g.mu.Unlock()
	cur := g.current.Add(1)
	defer g.current.Add(-1)
	for {
		old := g.max.Load()
		if cur <= old || g.max.CompareAndSwap(old, cur) {
			break
		}
	}
	if g.entered.Add(1) == g.want {
		g.once.Do(func() { close(g.all) })
	}
	rel := g.release
	if rel == nil {
		rel = g.all
	}
	select {
	case <-rel:
		return "ran " + code
	case <-ctx.Done():
		g.byCancel.Add(1)
		return "cancelled"
	case <-time.After(10 * time.Second):
		return "TIMEOUT: calls did not overlap"
	}
}

// delegateTurn is the parent's first answer: delegate_task calls d1.. for the tasks.
func delegateTurn(tasks ...string) fakeai.Turn {
	var calls []fakeai.Call
	for i, task := range tasks {
		calls = append(calls, call("delegate_task", args("task", task), fmt.Sprintf("d%d", i+1)))
	}
	return fakeai.Turn{ToolCalls: calls}
}

// standardPick: the parent delegates `tasks` and then answers "merged"; a child runs execute_python once
// with its task as code and answers "answer <task>".
func standardPick(tasks ...string) func(map[string]any) fakeai.Turn {
	return func(body map[string]any) fakeai.Turn {
		switch {
		case isChild(body):
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "answer " + childTask(body)}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", childTask(body)), "c-"+childTask(body))}}
		case lastOf(body)["role"] == "tool":
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn(tasks...)
	}
}

type subEnv struct {
	t      *testing.T
	ai     *routedAI
	rec    *recorder
	agent  *Agent
	events []event
}

func newSubEnv(t *testing.T, ex Executor, pick func(map[string]any) fakeai.Turn, mutate ...func(*Options)) *subEnv {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	e := &subEnv{t: t, ai: newRoutedAI(t, pick), rec: &recorder{}}
	o := Options{URL: e.ai.URL(), Token: "x", Model: "m", SystemPrompt: "PARENT", Execute: ex, OnEvent: e.rec.onEvent,
		Workspace: t.TempDir(), MaxSubagents: 3,
		SubagentPrompt: func(s Subagent) string { return fmt.Sprintf("CHILD %d %s", s.Index, s.Task) },
		Lessons:        func(map[string]any) string { return "Lesson saved." }}
	for _, m := range mutate {
		m(&o)
	}
	e.agent = New(o)
	return e
}

func (e *subEnv) eventsOf(kind string) []any {
	var out []any
	for _, ev := range e.rec.snapshot() {
		if ev.kind == kind {
			out = append(out, ev.data)
		}
	}
	return out
}

func TestSubagentsRunConcurrentlyAndAnswerInOrder(t *testing.T) {
	g := newGate(2) // both children must be inside Execute at the same time, or the gate times out
	e := newSubEnv(t, g, standardPick("alpha", "beta"))
	e.agent.Send("go", nil)
	eq(t, e.rec.last().kind, "done")
	if g.max.Load() != 2 {
		t.Fatalf("max concurrent executions %d, want 2", g.max.Load())
	}
	eq(t, toolMessages(e.agent), []string{"Subagent 1 finished.\n\nanswer alpha", "Subagent 2 finished.\n\nanswer beta"})
	// CallFrom: the child's own call id and its subagent.
	subs := map[string]gateCall{}
	for _, c := range g.froms {
		subs[c.code] = c
	}
	a := subs["alpha"]
	if a.id != "c-alpha" || a.sub == nil || a.sub.ID != "d1" || a.sub.Index != 1 || a.sub.Task != "alpha" {
		t.Fatalf("alpha: %+v %+v", a, a.sub)
	}
	if b := subs["beta"]; b.sub == nil || b.sub.ID != "d2" || b.sub.Index != 2 {
		t.Fatalf("beta: %+v", b.sub)
	}
	// Events: start and end per child, events of the child forwarded.
	starts, ends := e.eventsOf(EventSubagentStart), e.eventsOf(EventSubagentEnd)
	if len(starts) != 2 || len(ends) != 2 {
		t.Fatalf("starts %v ends %v", starts, ends)
	}
	for _, x := range ends {
		r := x.(SubagentResult)
		if r.Outcome != "done" || r.Answer != "answer "+r.Sub.Task || len(r.Messages) != 4 || r.Messages[0]["role"] != "user" || len(r.Usage) != 2 {
			t.Fatalf("end: %+v", r)
		}
	}
	for _, x := range e.eventsOf(EventSubagentEvent) {
		if k := x.(SubagentEvent).Kind; k == "done" || k == "error" || k == "stopped" {
			t.Fatalf("terminal event forwarded: %s", k)
		}
	}
	if len(e.eventsOf(EventSubagentEvent)) == 0 {
		t.Fatal("no forwarded child events")
	}
	// The parent's own events have only its answer text ("merged"), children's text is not in it.
	eq(t, e.rec.text(), "merged")
}

func TestSubagentsRespectTheCap(t *testing.T) {
	g := newGate(3)
	g.release = make(chan struct{})
	e := newSubEnv(t, g, standardPick("t1", "t2", "t3", "t4"))
	done := make(chan struct{})
	go func() { e.agent.Send("go", nil); close(done) }()
	select {
	case <-g.all:
	case <-time.After(10 * time.Second):
		t.Fatal("three children did not start")
	}
	// A short window in which a fourth child, if the cap were broken, would reach Execute.
	time.Sleep(100 * time.Millisecond)
	close(g.release)
	<-done
	if g.max.Load() != 3 {
		t.Fatalf("max concurrent %d, want 3", g.max.Load())
	}
	eq(t, len(toolMessages(e.agent)), 4)
	eq(t, toolMessages(e.agent)[3], "Subagent 4 finished.\n\nanswer t4")
}

func TestSubagentToolsAndNesting(t *testing.T) {
	pick := func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "ok"}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("delegate_task", args("task", "again"))}}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn("x")
	}
	e := newSubEnv(t, newGate(0), pick)
	e.agent.Send("go", nil)
	var parentTools, childTools []string
	var childMsgs []map[string]any
	for _, body := range e.ai.all() {
		if isChild(body) {
			childTools = toolNames(body)
			childMsgs = sentMessages(body)
		} else {
			parentTools = toolNames(body)
		}
	}
	has := func(list []string, n string) bool {
		for _, x := range list {
			if x == n {
				return true
			}
		}
		return false
	}
	if !has(parentTools, "delegate_task") || !has(parentTools, "save_lesson") {
		t.Fatalf("parent tools %v", parentTools)
	}
	if has(childTools, "delegate_task") || has(childTools, "save_lesson") || !has(childTools, "execute_python") {
		t.Fatalf("child tools %v", childTools)
	}
	if childMsgs[0]["content"] != "CHILD 1 x" {
		t.Fatalf("child system prompt %q", childMsgs[0]["content"])
	}
	// The child's delegate_task attempt got the unknown-tool answer.
	found := false
	for _, ev := range e.eventsOf(EventSubagentEnd) {
		for _, m := range ev.(SubagentResult).Messages {
			if m["role"] == "tool" && strings.HasPrefix(contentOf(m), "There is no tool delegate_task") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("nested delegate_task was not refused")
	}
}

func TestSubagentDefaultPromptIsParentsPlusAddendum(t *testing.T) {
	e := newSubEnv(t, newGate(0), func(body map[string]any) fakeai.Turn {
		if strings.HasPrefix(systemOf(body), "PARENT") && strings.Contains(systemOf(body), "subagent:") {
			return fakeai.Turn{Content: "child answer"}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn("x")
	}, func(o *Options) { o.SubagentPrompt = nil })
	e.agent.Send("go", nil)
	eq(t, toolMessages(e.agent), []string{"Subagent 1 finished.\n\nchild answer"})
}

func TestCancelStopsSubagents(t *testing.T) {
	g := newGate(2)
	g.release = make(chan struct{}) // never released: only the cancel frees them
	e := newSubEnv(t, g, standardPick("a", "b"))
	done := make(chan struct{})
	go func() { e.agent.Send("go", nil); close(done) }()
	select {
	case <-g.all:
	case <-time.After(10 * time.Second):
		t.Fatal("children did not start")
	}
	e.agent.Cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Send did not return after Cancel")
	}
	eq(t, e.rec.last().kind, "stopped")
	eq(t, g.byCancel.Load(), int32(2))
	ends := e.eventsOf(EventSubagentEnd)
	eq(t, len(ends), 2)
	for _, x := range ends {
		if x.(SubagentResult).Outcome != "stopped" {
			t.Fatalf("end %+v", x)
		}
	}
	// Both calls are answered (the next request must not be refused).
	eq(t, len(toolMessages(e.agent)), 2)
}

func TestSubagentFailureIsAnAnswer(t *testing.T) {
	e := newSubEnv(t, newGate(0), func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			return fakeai.Turn{Status: 400, Message: "model exploded"}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn("x")
	})
	e.agent.Send("go", nil)
	eq(t, e.rec.last().kind, "done")
	msgs := toolMessages(e.agent)
	eq(t, len(msgs), 1)
	if !strings.HasPrefix(msgs[0], "Subagent 1 failed: ") || !strings.Contains(msgs[0], "model exploded") {
		t.Fatalf("answer %q", msgs[0])
	}
	end := e.eventsOf(EventSubagentEnd)[0].(SubagentResult)
	if end.Outcome != "error" || !strings.Contains(end.Error, "model exploded") {
		t.Fatalf("end %+v", end)
	}
}

func TestUsageIncludesSubagents(t *testing.T) {
	e := newSubEnv(t, newGate(2), standardPick("a", "b"))
	e.agent.Send("go", nil)
	usage := e.agent.Usage()
	// parent: 2 requests; each child: 2 requests
	eq(t, len(usage), 6)
	counts := map[any]int{}
	for _, u := range usage {
		counts[u["subagent"]]++
	}
	eq(t, counts[nil], 2)
	eq(t, counts[1], 2)
	eq(t, counts[2], 2)
	if UsageTotal(usage)["input_tokens"] != int64(60) {
		t.Fatalf("total %v", UsageTotal(usage))
	}
}

func TestDelegateTaskArgumentsAndAvailability(t *testing.T) {
	pick := func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "ok"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("delegate_task", args("task", "  ")), call("delegate_task", "{broken")}}
	}
	e := newSubEnv(t, newGate(0), pick)
	e.agent.Send("go", nil)
	msgs := toolMessages(e.agent)
	eq(t, len(msgs), 2)
	contains(t, msgs[0], "No task given")
	contains(t, msgs[1], "Invalid JSON arguments")
	eq(t, len(e.eventsOf(EventSubagentStart)), 0)

	// MaxSubagents 0: no tool, and a call to it gets the unknown-tool answer.
	e2 := newSubEnv(t, newGate(0), pick, func(o *Options) { o.MaxSubagents = 0 })
	e2.agent.Send("go", nil)
	for _, n := range toolNames(e2.ai.all()[0]) {
		if n == "delegate_task" {
			t.Fatal("delegate_task offered with MaxSubagents 0")
		}
	}
	contains(t, toolMessages(e2.agent)[0], "There is no tool delegate_task")
}

func TestContextAndClipAndMixedCalls(t *testing.T) {
	long := strings.Repeat("z", 13000)
	pick := func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			return fakeai.Turn{Content: long}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "ok"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{
			call("execute_python", args("purpose", "p", "code", "print(1)"), "e1"),
			call("delegate_task", args("task", "T", "context", "id 7"), "d1"),
			call("execute_python", args("purpose", "p", "code", "print(2)"), "e2"),
		}}
	}
	g := newGate(0)
	g.release = func() chan struct{} { c := make(chan struct{}); close(c); return c }()
	e := newSubEnv(t, g, pick)
	e.agent.Send("go", nil)
	msgs := toolMessages(e.agent)
	eq(t, len(msgs), 3)
	eq(t, msgs[0], "ran print(1)")
	eq(t, msgs[2], "ran print(2)")
	if !strings.HasPrefix(msgs[1], "Subagent 1 finished.\n\nzzz") || !strings.Contains(msgs[1], "(1000 more characters not shown)") {
		t.Fatalf("clip: %q", msgs[1][len(msgs[1])-60:])
	}
	// The child's first user message carries the context.
	for _, body := range e.ai.all() {
		if isChild(body) {
			eq(t, contentOf(sentMessages(body)[1]), "T\n\nContext:\nid 7")
		}
	}
	// The parent's own calls carry their call id and no subagent.
	for _, c := range g.froms {
		if c.code == "print(1)" && (c.id != "e1" || c.sub != nil) {
			t.Fatalf("parent call: %+v", c)
		}
	}
}

func TestRestoreContinuesSubagentNumbering(t *testing.T) {
	e := newSubEnv(t, newGate(0), func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			return fakeai.Turn{Content: "child"}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "ok"}
		}
		return delegateTurn("x")
	})
	old := []Message{
		{"role": "user", "content": "before"},
		{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": "o1", "type": "function", "function": map[string]any{"name": "delegate_task", "arguments": `{"task":"a"}`}},
			map[string]any{"id": "o2", "type": "function", "function": map[string]any{"name": "delegate_task", "arguments": `{"task":"b"}`}}}},
		{"role": "tool", "tool_call_id": "o1", "content": "Subagent 1 finished.\n\nr"},
		{"role": "tool", "tool_call_id": "o2", "content": "Subagent 2 finished.\n\nr"},
		{"role": "assistant", "content": "done"},
	}
	e.agent.Restore(old, nil)
	e.agent.Send("more", nil)
	eq(t, toolMessages(e.agent)[2], "Subagent 3 finished.\n\nchild")
	eq(t, e.eventsOf(EventSubagentStart)[0].(Subagent).Index, 3)
}

func TestThreeSubagentsAndReadersAreRaceFree(t *testing.T) {
	g := newGate(0)
	g.release = func() chan struct{} { c := make(chan struct{}); close(c); return c }()
	e := newSubEnv(t, g, standardPick("a", "b", "c"))
	stop := make(chan struct{})
	go func() { // readers while the children run
		for {
			select {
			case <-stop:
				return
			default:
				e.agent.Messages()
				e.agent.Usage()
				e.agent.ToolDefinitions()
			}
		}
	}()
	defer close(stop)
	e.agent.Send("go", nil)
	if len(e.agent.Usage()) != 3*2+2 {
		t.Fatalf("usage %d", len(e.agent.Usage()))
	}
}

// A repeated delegate_task call id (servers without ids number them anew after a restart) gives the new
// subagent a unique ID; CallID stays the call's id.
func TestRepeatedCallIDGivesAUniqueSubagentID(t *testing.T) {
	e := newSubEnv(t, newGate(0), func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			return fakeai.Turn{Content: "child"}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "ok"}
		}
		return delegateTurn("again") // call id "d1"
	})
	old := []Message{
		{"role": "user", "content": "before"},
		{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": "d1", "type": "function", "function": map[string]any{"name": "delegate_task", "arguments": `{"task":"a"}`}}}},
		{"role": "tool", "tool_call_id": "d1", "content": "Subagent 1 finished.\n\nr"},
		{"role": "assistant", "content": "done"},
	}
	e.agent.Restore(old, nil)
	e.agent.Send("more", nil)
	sub := e.eventsOf(EventSubagentStart)[0].(Subagent)
	if sub.ID != "d1-2" || sub.CallID != "d1" || sub.Index != 2 {
		t.Fatalf("%+v", sub)
	}
}
