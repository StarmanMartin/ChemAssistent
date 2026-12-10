package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

// opsCatalog: some core tools, the three operation tools and non-core tools.
type opsCatalog struct{ tools []chemmcp.Tool }

func newOpsCatalog() opsCatalog {
	mk := func(name, effect string) chemmcp.Tool {
		return chemmcp.Tool{Name: name, Description: name, Effect: effect}
	}
	return opsCatalog{[]chemmcp.Tool{
		mk("update_wellplate", "write"), mk("delete_analysis", "destructive"), mk("get_sample", "read"),
		mk("get_collection", "read"), mk("create_collection", "write"), mk("create_wellplate", "write"),
		mk("find_operation", "read"), mk("run_read_operation", "read"), mk("run_write_operation", "destructive"),
	}}
}

func (c opsCatalog) Tools() []chemmcp.Tool { return c.tools }
func (c opsCatalog) Render(_ context.Context, name string, _ map[string]any) (string, error) {
	return "# rendered " + name, nil
}

func chemNames(request map[string]any) []string {
	var out []string
	for _, n := range toolNames(request) {
		if strings.HasPrefix(n, "chemotion_") {
			out = append(out, n)
		}
	}
	return out
}

func TestCoreToolsThenGrowthAtTheEnd(t *testing.T) {
	ex := &chemExec{reply: "The code ran successfully.\n\nresult = [{\"name\":\"delete_analysis\",\"effect\":\"destructive\"},{\"name\":\"nope\"},{\"name\":\"update_wellplate\"}]"}
	step := 0
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			return fakeai.Turn{Content: "x"}
		}
		if lastOf(body)["role"] == "tool" {
			step++
			switch step {
			case 1:
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_run_write_operation", args("operation", "delete_analysis", "arguments", args("confirm", true)), "w1")}}
			case 2:
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_wellplate", args(), "d1")}}
			}
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_find_operation", args("query", "delete"), "f1")}}
	}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	reqs := e.ai.all()
	if len(reqs) != 4 {
		t.Fatalf("%d requests", len(reqs))
	}
	core := []string{"chemotion_get_collection", "chemotion_get_sample", "chemotion_create_collection", "chemotion_find_operation",
		"chemotion_run_read_operation", "chemotion_run_write_operation"}
	eq(t, chemNames(reqs[0]), core)
	eq(t, chemNames(reqs[1]), append(append([]string(nil), core...), "chemotion_delete_analysis", "chemotion_update_wellplate"))
	eq(t, chemNames(reqs[3]), append(append([]string(nil), core...), "chemotion_delete_analysis", "chemotion_update_wellplate", "chemotion_create_wellplate"))
	// The tools array of request k is a prefix of request k+1's.
	for k := 0; k+1 < len(reqs); k++ {
		a, b := reqs[k]["tools"].([]any), reqs[k+1]["tools"].([]any)
		if len(a) > len(b) || !reflect.DeepEqual(a, b[:len(a)]) {
			t.Fatalf("tools of request %d are not a prefix of request %d", k, k+1)
		}
	}
	// Effect and operation of the delegated call: delete_analysis is destructive.
	var found bool
	for _, c := range ex.calls {
		if c.call.Name == "run_write_operation" {
			found = true
			eq(t, c.call.Effect, "destructive")
			eq(t, c.call.Operation, "delete_analysis")
		}
		if c.call.Name == "find_operation" {
			eq(t, c.call.Operation, "")
		}
	}
	if !found {
		t.Fatal("no run_write_operation call")
	}
	// Restore gives the same list.
	e2 := newSubEnv(t, ex, func(map[string]any) fakeai.Turn { return fakeai.Turn{Content: "x"} },
		func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e2.agent.Restore(e.agent.Messages(), nil)
	eq(t, e2.agent.ToolDefinitions(), e.agent.ToolDefinitions())
}

func TestEffectOfWriteOperation(t *testing.T) {
	ex := &chemExec{}
	step := 0
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			step++
			if step == 1 {
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_run_write_operation", args("operation", "update_wellplate"), "w2")}}
			}
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_run_write_operation", args("operation", "delete_analysis"), "w1")}}
	}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	if len(ex.calls) != 2 {
		t.Fatalf("%+v", ex.calls)
	}
	eq(t, ex.calls[0].call.Effect, "destructive")
	eq(t, ex.calls[1].call.Effect, "write")
	eq(t, ex.calls[1].call.Operation, "update_wellplate")
}

func TestSubagentGrowsFromItsOwnMessages(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "child done"}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_update_wellplate", args(), "k1")}}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn("x")
	}, func(o *Options) { o.Chemotion = newOpsCatalog() })
	e.agent.Send("go", nil)
	var childReqs, parentReqs []map[string]any
	for _, b := range e.ai.all() {
		if isChild(b) {
			childReqs = append(childReqs, b)
		} else {
			parentReqs = append(parentReqs, b)
		}
	}
	if len(childReqs) != 2 {
		t.Fatalf("child requests %d", len(childReqs))
	}
	if n := chemNames(childReqs[0]); n[len(n)-1] == "chemotion_update_wellplate" {
		t.Fatalf("grown too early: %v", n)
	}
	if n := chemNames(childReqs[1]); n[len(n)-1] != "chemotion_update_wellplate" {
		t.Fatalf("child did not grow: %v", n)
	}
	for _, b := range parentReqs { // the parent never called it
		for _, n := range chemNames(b) {
			if n == "chemotion_update_wellplate" {
				t.Fatal("parent grew from the child's calls")
			}
		}
	}
}

func msg(role, content string, kv ...any) Message {
	m := Message{"role": role, "content": content}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestCutOldToolResults(t *testing.T) {
	long := strings.Repeat("abcdefghij", 100)
	msgs := []Message{
		msg("system", "S"),
		msg("user", "u1"), msg("assistant", ""), msg("tool", long, "tool_call_id", "a"), msg("tool", "short", "tool_call_id", "b"),
		msg("user", "u2"), msg("tool", long, "tool_call_id", "c"),
		msg("user", "u3"), msg("tool", long, "tool_call_id", "d"),
	}
	orig := append([]Message(nil), msgs...)
	out := CutOldToolResults(msgs, 2, CutKeepChars)
	if !reflect.DeepEqual(msgs, orig) || msgs[3]["content"] != long {
		t.Fatal("input modified")
	}
	eq(t, out[3]["content"], long[:300]+"\n"+CutNote)
	eq(t, out[3]["tool_call_id"], "a")
	eq(t, out[3]["role"], "tool")
	eq(t, out[4]["content"], "short")
	eq(t, out[6]["content"], long) // previous turn stays
	eq(t, out[8]["content"], long)
	// idempotent
	eq(t, CutOldToolResults(out, 2, CutKeepChars), out)
	// turns off / fewer turns than N: untouched
	if got := CutOldToolResults(msgs, 0, 300); !reflect.DeepEqual(got, msgs) {
		t.Fatal("0 changed")
	}
	eq(t, CutOldToolResults(msgs[:6], 2, 300)[3]["content"], long)
	// view_page's image message is not a user turn
	img := append(append([]Message(nil), msgs...), Message{"role": "user", "content": ImagesNote + " x"})
	eq(t, CutOldToolResults(img, 2, 300)[6]["content"], long)
	// current turn with N=1 cuts u2's result
	eq(t, CutOldToolResults(msgs, 1, 300)[6]["content"], long[:300]+"\n"+CutNote)
}

func TestHistoryTurnsOnlyCutsTheRequest(t *testing.T) {
	long := strings.Repeat("0123456789", 100)
	run := func(turns int) (*subEnv, []map[string]any) {
		ex := &chemExec{reply: long}
		e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "ok"}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_get_collection", args(), "g")}}
		}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0; o.HistoryTurns = turns })
		for _, m := range []string{"one", "two", "three"} {
			e.agent.Send(m, nil)
		}
		return e, e.ai.all()
	}
	e, reqs := run(2)
	last := sentMessages(reqs[len(reqs)-1])
	var contents []string
	for _, m := range last {
		if m["role"] == "tool" {
			contents = append(contents, contentOf(m))
		}
	}
	// 3 turns x (tool answer) + ... the first turn's answer is cut, the others complete
	if len(contents) != 3 || !strings.HasSuffix(contents[0], CutNote) || contents[1] != long || contents[2] != long {
		t.Fatalf("lens %d", len(contents))
	}
	for _, m := range e.agent.Messages() {
		if m["role"] == "tool" && m["content"] != long {
			t.Fatal("a.messages were cut")
		}
	}
	// HistoryTurns 0: no cut anywhere.
	_, reqs0 := run(0)
	for _, r := range reqs0 {
		for _, m := range sentMessages(r) {
			if m["role"] == "tool" && contentOf(m) != long {
				t.Fatal("cut with HistoryTurns 0")
			}
		}
	}
}
