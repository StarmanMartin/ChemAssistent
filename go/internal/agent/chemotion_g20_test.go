package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// argsCatalog: a tool with a schema whose render fails.
type argsCatalog struct{}

func (argsCatalog) Tools() []chemmcp.Tool {
	return []chemmcp.Tool{{Name: "delete_sample", Effect: "destructive", InputSchema: map[string]any{
		"type": "object", "required": []any{"id"},
		"properties": map[string]any{"note": map[string]any{}, "confirm": map[string]any{"type": "boolean"},
			"id": map[string]any{"type": "integer"}}}}}
}

func (argsCatalog) Render(context.Context, string, map[string]any) (string, error) {
	return "", errors.New("boom")
}

func TestPaddedToolNameIsTrimmedInTheNextRequest(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("list_files \n", args(), "p1")}}
	}, func(o *Options) { o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	reqs := e.ai.all()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	var seen string
	for _, m := range sentMessages(reqs[1]) {
		if calls, ok := m["tool_calls"].([]any); ok {
			seen = calls[0].(map[string]any)["function"].(map[string]any)["name"].(string)
		}
	}
	eq(t, seen, "list_files")
	if got := toolMessages(e.agent); len(got) != 1 || strings.Contains(got[0], "There is no tool") {
		t.Fatalf("list_files was not dispatched: %v", got)
	}
}

func TestInvalidToolNameIsReplacedAndAnswered(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("read file!", args(), "i1"), call("  ", args(), "i2")}}
	}, func(o *Options) { o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	got := toolMessages(e.agent)
	if len(got) != 2 || !strings.HasPrefix(got[0], `There is no tool "read file!". Use one of:`) ||
		!strings.HasPrefix(got[1], `There is no tool "  ". Use one of:`) {
		t.Fatalf("answers: %q", got)
	}
	reqs := e.ai.all()
	for _, m := range sentMessages(reqs[1]) {
		if calls, ok := m["tool_calls"].([]any); ok {
			for _, c := range calls {
				eq(t, c.(map[string]any)["function"].(map[string]any)["name"], "invalid_tool_name")
			}
		}
	}
}

func TestUnknownToolDidYouMean(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("create_collection", args("name", "X"), "d1"),
			call("read_fil", args(), "d2"), call("zzzzzzzz", args(), "d3")}}
	}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	got := toolMessages(e.agent)
	if len(got) != 3 || !strings.HasSuffix(got[0], "Did you mean `chemotion_create_collection`?") ||
		!strings.HasSuffix(got[1], "Did you mean `read_file`?") || strings.Contains(got[2], "Did you mean") {
		t.Fatalf("answers: %q", got)
	}
}

func TestRenderErrorListsTheArguments(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_delete_sample", args("id", 1), "c1")}}
	}, func(o *Options) { o.Chemotion = argsCatalog{}; o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	eq(t, toolMessages(e.agent), []string{"Error: boom\nArguments of chemotion_delete_sample: id (integer, required), confirm (boolean), note"})
}

// WPG20.4: in one tool-mode conversation every request has the same system prompt and each request's
// tool list starts with the previous one's.
func TestRequestsAreCacheStable(t *testing.T) {
	ex := &chemExec{reply: "The code ran successfully.\n\nresult = [{\"name\":\"update_wellplate\"}]"}
	step := 0
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			step++
			switch step {
			case 1:
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_wellplate", args(), "s2")}}
			case 2:
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("list_files", args(), "s3")}}
			}
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_find_operation", args("query", "plate"), "s1")}}
	}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	reqs := e.ai.all()
	if len(reqs) < 4 {
		t.Fatalf("%d requests", len(reqs))
	}
	for k := 1; k < len(reqs); k++ {
		if systemOf(reqs[k]) != systemOf(reqs[0]) {
			t.Fatalf("system prompt of request %d differs", k)
		}
		a, b := toolNames(reqs[k-1]), toolNames(reqs[k])
		if len(a) > len(b) || !reflect.DeepEqual(a, b[:len(a)]) {
			t.Fatalf("tools of request %d are not a prefix of request %d:\n%v\n%v", k-1, k, a, b)
		}
	}
	if len(toolNames(reqs[len(reqs)-1])) <= len(toolNames(reqs[0])) {
		t.Fatal("the tool list did not grow")
	}
}

// ---- G20 round 2: find before code ----

func findGatePick(turns func(step int) []fakeai.Call) func(map[string]any) fakeai.Turn {
	step := 0
	return func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "child done"}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_python", args("purpose", "p", "code", "child_code()"), "cc1")}}
		}
		if lastOf(body)["role"] == "tool" {
			step++
			if c := turns(step); c != nil {
				return fakeai.Turn{ToolCalls: c}
			}
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: turns(0)}
	}
}

func py(id string) fakeai.Call {
	return call("execute_python", args("purpose", "p", "code", "x = 1"), id)
}

func TestFindFirstGate(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, findGatePick(func(step int) []fakeai.Call {
		if step <= 1 {
			return []fakeai.Call{py("p1")}
		}
		return nil
	}), func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	eq(t, toolMessages(e.agent), []string{FindFirstAnswer, tools.RanText + " ok"})
	if len(ex.calls) != 1 {
		t.Fatalf("executor calls %d", len(ex.calls))
	}
}

func TestFindFirstGateOpensAfterFind(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, findGatePick(func(step int) []fakeai.Call {
		switch step {
		case 0:
			return []fakeai.Call{call("chemotion_find_operation", args("query", "q"), "f1")}
		case 1:
			return []fakeai.Call{py("p1")}
		}
		return nil
	}), func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	if len(ex.calls) != 2 || strings.Contains(strings.Join(toolMessages(e.agent), "|"), "Not run") {
		t.Fatalf("calls %d, answers %q", len(ex.calls), toolMessages(e.agent))
	}
}

func TestFindFirstGateSkillModeAndJupyter(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{py("p1")}}
	}, func(o *Options) { o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	if len(ex.calls) != 1 {
		t.Fatalf("skill mode: %d calls", len(ex.calls))
	}
	// execute_jupyter is not gated.
	ex3 := &chemExec{}
	e3 := newSubEnv(t, ex3, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("execute_jupyter", args("purpose", "p", "code", "1+1"), "j1")}}
	}, func(o *Options) { o.Chemotion = newOpsCatalog(); o.Exchange = t.TempDir(); o.MaxSubagents = 0 })
	e3.agent.Send("go", nil)
	if len(ex3.calls) != 1 || ex3.calls[0].target != "jupyter" {
		t.Fatalf("jupyter: %+v", ex3.calls)
	}
}

func TestFindFirstGateParallelCalls(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, findGatePick(func(step int) []fakeai.Call {
		if step == 0 {
			return []fakeai.Call{py("p1"), py("p2")}
		}
		if step == 1 {
			return []fakeai.Call{py("p3")}
		}
		return nil
	}), func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	eq(t, toolMessages(e.agent), []string{FindFirstAnswer, FindFirstAnswer, tools.RanText + " ok"})
	if len(ex.calls) != 1 {
		t.Fatalf("executor calls %d", len(ex.calls))
	}
}

func TestFindFirstGateSubagentHasItsOwn(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, findGatePick(func(step int) []fakeai.Call {
		if step == 0 {
			return []fakeai.Call{call("chemotion_find_operation", args("query", "q"), "f1"), call("delegate_task", args("task", "t"), "d1")}
		}
		return nil
	}), func(o *Options) { o.Chemotion = newOpsCatalog() })
	e.agent.Send("go", nil)
	// The parent found; the child has not: its execute_python is refused and the executor never ran.
	for _, c := range ex.calls {
		if c.code == "child_code()" {
			t.Fatalf("the child's code ran: %+v", ex.calls)
		}
	}
	if len(ex.calls) != 1 {
		t.Fatalf("executor calls %+v", ex.calls)
	}
}

func TestFindFirstGateRestore(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, findGatePick(func(step int) []fakeai.Call { return nil }),
		func(o *Options) { o.Chemotion = newOpsCatalog(); o.MaxSubagents = 0 })
	e.agent.Restore([]Message{
		{"role": "user", "content": "go"},
		{"role": "assistant", "tool_calls": []any{map[string]any{"id": "p0", "type": "function",
			"function": map[string]any{"name": "execute_python", "arguments": `{"purpose":"p","code":"x"}`}}}},
		{"role": "tool", "tool_call_id": "p0", "content": FindFirstAnswer},
	}, nil)
	if e.agent.findFirstGate("new") {
		t.Fatal("the gate fires a second time after Restore")
	}
}
