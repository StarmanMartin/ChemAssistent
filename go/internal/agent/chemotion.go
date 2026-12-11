package agent

import (
	"context"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// G18: chemotion_api's MCP tools as model tools. A call of one is an execute_python call whose code the
// catalog wrote: same target "chemotion", same card, same kernel; the tool's identity travels on the
// context (ChemotionCallFrom).

// ChemotionTools is the catalog the agent offers (the app and the headless program implement it).
type ChemotionTools interface {
	// Tools are the visible tools (Visible already applied).
	Tools() []chemmcp.Tool
	// Render is the Python code of one call; name is without the prefix. An error (unknown tool,
	// invalid arguments, a missing confirm) goes back to the model as the answer.
	Render(ctx context.Context, name string, args map[string]any) (string, error)
}

// ChemotionCall is a chemotion_ tool call as the executor sees it.
type ChemotionCall struct {
	Name      string         // without prefix, e.g. "create_collection"
	Arguments map[string]any // as the model sent them (decoded)
	Raw       string         // the raw JSON arguments
	Effect    string         // "read" | "write" | "destructive"
	// Operation (G19): for run_read_operation/run_write_operation the delegated tool (arguments
	// "operation"); "" otherwise.
	Operation string
	// Guessed: Effect is EffectOf's fallback by wrapper name, not the catalog's (a run_*_operation whose
	// operation the visible tools do not list). The "read" auto-run (D1) does not trust it.
	Guessed bool
}

type chemotionCallKey struct{}

// WithChemotionCall is ctx carrying the chemotion_ tool call being run (the agent sets it on the
// context it passes to Executor.Execute).
func WithChemotionCall(ctx context.Context, c ChemotionCall) context.Context {
	return context.WithValue(ctx, chemotionCallKey{}, c)
}

// ChemotionCallFrom is what WithChemotionCall put on ctx; false for a plain execute_python call.
func ChemotionCallFrom(ctx context.Context) (ChemotionCall, bool) {
	if ctx == nil {
		return ChemotionCall{}, false
	}
	c, ok := ctx.Value(chemotionCallKey{}).(ChemotionCall)
	return c, ok
}

// chemotionCoreDefs are the model's definitions of the core catalog tools (G19, chemmcp.CoreTools
// order; only the visible ones).
func (a *Agent) chemotionCoreDefs() []tools.Tool {
	if a.opts.Chemotion == nil {
		return nil
	}
	visible := a.opts.Chemotion.Tools()
	var list []tools.Tool
	for _, name := range chemmcp.CoreTools {
		if t, ok := chemmcp.Find(visible, name); ok {
			list = append(list, tools.ChemotionTool(t))
		}
	}
	return list
}

// chemotionGrownDefs are the definitions of the non-core tools the conversation has used or found
// (G19, owner D1), first seen first. Derived from a.messages alone, so Restore and subagents (their
// own messages) get the same list, and it never shrinks: messages are only appended.
func (a *Agent) chemotionGrownDefs() []tools.Tool {
	if a.opts.Chemotion == nil {
		return nil
	}
	visible := a.opts.Chemotion.Tools()
	var list []tools.Tool
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] || chemmcp.IsCore(name) {
			return
		}
		if t, ok := chemmcp.Find(visible, name); ok {
			seen[name] = true
			list = append(list, tools.ChemotionTool(t))
		}
	}
	finds := map[string]bool{} // ids of find_operation calls
	for _, m := range a.messages {
		switch m["role"] {
		case "assistant":
			for _, call := range toolCallsOf(m) {
				name := pyStr(asMap(call["function"])["name"])
				if !strings.HasPrefix(name, tools.ChemotionPrefix) {
					continue
				}
				short := strings.TrimPrefix(name, tools.ChemotionPrefix)
				if short == "find_operation" {
					finds[pyStr(call["id"])] = true
				} else {
					add(short)
				}
			}
		case "tool":
			if finds[pyStr(m["tool_call_id"])] {
				for _, n := range chemmcp.FoundNames(MessageText(m["content"]), visible) {
					add(n)
				}
			}
		}
	}
	return list
}

// dispatchChemotion answers a chemotion_<tool> call; ok is false when name is not a visible tool.
func (a *Agent) dispatchChemotion(ctx context.Context, name string, arguments map[string]any, raw string) (string, bool) {
	answer, ok := CallChemotion(ctx, a.opts.Chemotion, ExecutorFunc(a.execute), name, arguments, raw)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(answer, "Error: ") {
		return answer, true // a refused render: nothing ran
	}
	return a.noteRun(answer), true
}

// CallChemotion is one chemotion_<tool> call: render it with cat, then run the code through ex as an
// execute_python call (target "chemotion", tool = name, the call on the context). ok is false when
// name is not one of cat's visible tools. A render error is the answer "Error: …" and nothing runs.
// The agent and the CLI bridge (mcp-bridge, through the app) both use it.
func CallChemotion(ctx context.Context, cat ChemotionTools, ex Executor, name string, arguments map[string]any, raw string) (string, bool) {
	if cat == nil || ex == nil || !strings.HasPrefix(name, tools.ChemotionPrefix) {
		return "", false
	}
	short := strings.TrimPrefix(name, tools.ChemotionPrefix)
	var tool *chemmcp.Tool
	for _, t := range cat.Tools() {
		if t.Name == short {
			t := t
			tool = &t
			break
		}
	}
	if tool == nil {
		return "", false
	}
	code, err := cat.Render(ctx, short, arguments)
	if err != nil {
		return "Error: " + err.Error() + "\nArguments of " + name + ": " + chemmcp.ArgumentsHelp(*tool), true
	}
	if raw == "" {
		raw = "{}"
	}
	call := ChemotionCall{Name: short, Arguments: arguments, Raw: raw, Effect: chemmcp.EffectOf(cat.Tools(), short, arguments)}
	if short == chemmcp.RunReadOperation || short == chemmcp.RunWriteOperation {
		call.Operation, _ = arguments["operation"].(string)
		t, found := chemmcp.Find(cat.Tools(), call.Operation)
		call.Guessed = !found || t.Effect == ""
	}
	return ex.Execute(WithChemotionCall(ctx, call), tools.ToolSummary(name, arguments), code, "chemotion", name), true
}

// noteRun is the failed-run bookkeeping of execute_python and the chemotion_ tools: a failed run is
// remembered; the next successful one gets the lesson reminder (once per fixed failure).
func (a *Agent) noteRun(answer string) string {
	if strings.Contains(answer, tools.FailedText) {
		a.mu.Lock()
		a.failedRun = true
		a.mu.Unlock()
	} else if strings.Contains(answer, tools.RanText) {
		a.mu.Lock()
		reminder := a.failedRun
		a.failedRun = false
		a.mu.Unlock()
		if reminder && !a.opts.Headless && a.opts.Subagent == nil { // a child has no save_lesson
			answer += "\n\n" + tools.LessonReminder
		}
	}
	return answer
}

// FindFirstAnswer is the answer to the first execute_python call of a tool-mode conversation that
// came before any chemotion_find_operation call (G20 round 2, owner decision): nothing runs.
const FindFirstAnswer = "Not run: call chemotion_find_operation first with what this code should do — a chemotion_ tool may already do it. If none fits, send the code again."

// findFirstGate reports whether this execute_python call is refused: the agent offers
// chemotion_find_operation, its messages hold no call of it and no earlier refusal. Derived from the
// messages alone (Restore and subagents, which have their own, behave the same). Calls of one message
// are all refused: only the messages before the one holding callID count.
func (a *Agent) findFirstGate(callID string) bool {
	if a.opts.Chemotion == nil {
		return false
	}
	if _, ok := chemmcp.Find(a.opts.Chemotion.Tools(), "find_operation"); !ok {
		return false
	}
	find := tools.ChemotionPrefix + "find_operation"
	a.mu.Lock()
	defer a.mu.Unlock()
	end := len(a.messages)
	if callID != "" { // the newest message holding this call: only what is before it counts
		for i := len(a.messages) - 1; i >= 0; i-- {
			found := false
			for _, call := range toolCallsOf(a.messages[i]) {
				found = found || pyStr(call["id"]) == callID
			}
			if found {
				end = i
				break
			}
		}
	}
	for _, m := range a.messages[:end] {
		switch m["role"] {
		case "assistant":
			for _, call := range toolCallsOf(m) {
				if pyStr(asMap(call["function"])["name"]) == find {
					return false
				}
			}
		case "tool":
			if MessageText(m["content"]) == FindFirstAnswer {
				return false
			}
		}
	}
	return true
}
