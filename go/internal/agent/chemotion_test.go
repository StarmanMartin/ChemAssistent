package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

type fakeCatalog struct{}

func (fakeCatalog) Tools() []chemmcp.Tool {
	return []chemmcp.Tool{
		{Name: "create_collection", Description: "Creates a collection.", Effect: chemmcp.EffectWrite,
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}},
		{Name: "delete_sample", Description: "Deletes.", Effect: chemmcp.EffectDestructive},
	}
}

func (fakeCatalog) Render(_ context.Context, name string, args map[string]any) (string, error) {
	if name == "delete_sample" {
		return "", errors.New("delete_sample needs confirm: true")
	}
	return "# rendered " + name + " " + args["name"].(string), nil
}

type chemExec struct {
	mu    sync.Mutex
	calls []chemExecCall
	reply string
}

type chemExecCall struct {
	purpose, code, target, tool string
	call                        ChemotionCall
	ok                          bool
}

func (e *chemExec) Execute(ctx context.Context, purpose, code, target, tool string) string {
	c, ok := ChemotionCallFrom(ctx)
	e.mu.Lock()
	e.calls = append(e.calls, chemExecCall{purpose, code, target, tool, c, ok})
	e.mu.Unlock()
	if e.reply != "" {
		return e.reply
	}
	return tools.RanText + " ok"
}

func TestChemotionToolCallRunsRenderedCode(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_collection", args("name", "X"), "c1")}}
	}, func(o *Options) { o.Chemotion = fakeCatalog{}; o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	if len(ex.calls) != 1 {
		t.Fatalf("calls %+v", ex.calls)
	}
	c := ex.calls[0]
	eq(t, c.target, "chemotion")
	eq(t, c.tool, "chemotion_create_collection")
	eq(t, c.code, "# rendered create_collection X")
	eq(t, c.purpose, tools.ToolSummary("chemotion_create_collection", args("name", "X")))
	if !c.ok || c.call.Name != "create_collection" || c.call.Effect != "write" || c.call.Arguments["name"] != "X" ||
		!strings.Contains(c.call.Raw, `"name"`) {
		t.Fatalf("call %+v", c.call)
	}
	// The model got the executor's answer.
	if got := toolMessages(e.agent); len(got) != 1 || !strings.HasPrefix(got[0], tools.RanText) {
		t.Fatalf("tool messages %v", got)
	}
}

func TestChemotionRenderErrorIsTheAnswerWithoutExecuting(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_delete_sample", args("id", 1), "c1")}}
	}, func(o *Options) { o.Chemotion = fakeCatalog{}; o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	if len(ex.calls) != 0 {
		t.Fatalf("executor called: %+v", ex.calls)
	}
	eq(t, toolMessages(e.agent), []string{"Error: delete_sample needs confirm: true\nArguments of chemotion_delete_sample: none"})
}

func TestChemotionUnknownToolFallsThrough(t *testing.T) {
	ex := &chemExec{}
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_nope", args(), "c1")}}
	}, func(o *Options) { o.Chemotion = fakeCatalog{}; o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	got := toolMessages(e.agent)
	if len(ex.calls) != 0 || len(got) != 1 || !strings.HasPrefix(got[0], "There is no tool chemotion_nope") {
		t.Fatalf("%v %v", ex.calls, got)
	}
}

func TestChemotionToolListAndSubagents(t *testing.T) {
	ex := &chemExec{}
	pick := func(body map[string]any) fakeai.Turn {
		if isChild(body) {
			if lastOf(body)["role"] == "tool" {
				return fakeai.Turn{Content: "child done"}
			}
			return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_collection", args("name", "K"), "k1")}}
		}
		if lastOf(body)["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		return delegateTurn("x")
	}
	e := newSubEnv(t, ex, pick, func(o *Options) { o.Chemotion = fakeCatalog{} })
	e.agent.Send("go", nil)
	for _, body := range e.ai.all() {
		names := toolNames(body)
		if !strings.Contains(strings.Join(names, ","), "chemotion_create_collection") {
			t.Fatalf("tools without chemotion_: %v", names)
		}
		// G19: the core tools come after the built-in ones; delete_sample is not core and not found yet
		if names[len(names)-1] != "chemotion_create_collection" || strings.Contains(strings.Join(names, ","), "delete_sample") {
			t.Fatalf("order %v", names)
		}
	}
	if len(ex.calls) != 1 || ex.calls[0].tool != "chemotion_create_collection" || ex.calls[0].code != "# rendered create_collection K" {
		t.Fatalf("child call %+v", ex.calls)
	}
	// Skill mode: none of them.
	e2 := newSubEnv(t, ex, pick)
	for _, tl := range e2.agent.ToolDefinitions() {
		if strings.HasPrefix(tl["function"].(map[string]any)["name"].(string), "chemotion_") {
			t.Fatal("chemotion_ tool in skill mode")
		}
	}
}

func TestChemotionFailedRunGetsLessonReminder(t *testing.T) {
	ex := &chemExec{reply: tools.FailedText}
	n := 0
	e := newSubEnv(t, ex, func(body map[string]any) fakeai.Turn {
		if lastOf(body)["role"] == "tool" {
			n++
			if n == 1 {
				ex.mu.Lock()
				ex.reply = tools.RanText
				ex.mu.Unlock()
				return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_collection", args("name", "X"), "c2")}}
			}
			return fakeai.Turn{Content: "done"}
		}
		return fakeai.Turn{ToolCalls: []fakeai.Call{call("chemotion_create_collection", args("name", "X"), "c1")}}
	}, func(o *Options) { o.Chemotion = fakeCatalog{}; o.MaxSubagents = 0 })
	e.agent.Send("go", nil)
	got := toolMessages(e.agent)
	if len(got) != 2 || !strings.HasSuffix(got[1], tools.LessonReminder) {
		t.Fatalf("%v", got)
	}
}
