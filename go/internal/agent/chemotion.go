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

// chemotionToolDefs are the model's definitions of the catalog's tools.
func (a *Agent) chemotionToolDefs() []tools.Tool {
	if a.opts.Chemotion == nil {
		return nil
	}
	var list []tools.Tool
	for _, t := range a.opts.Chemotion.Tools() {
		list = append(list, tools.ChemotionTool(t))
	}
	return list
}

// dispatchChemotion answers a chemotion_<tool> call; ok is false when name is not a visible tool.
func (a *Agent) dispatchChemotion(ctx context.Context, name string, arguments map[string]any, raw string) (string, bool) {
	cat := a.opts.Chemotion
	if cat == nil || !strings.HasPrefix(name, tools.ChemotionPrefix) {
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
		return "Error: " + err.Error(), true
	}
	call := ChemotionCall{Name: short, Arguments: arguments, Raw: raw, Effect: tool.Effect}
	answer := a.execute(WithChemotionCall(ctx, call), tools.ToolSummary(name, arguments), code, "chemotion", name)
	return a.noteRun(answer), true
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
