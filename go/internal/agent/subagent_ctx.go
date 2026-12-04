package agent

import "context"

// G14 (owner T38): subagents. The types and context helpers here are the contract between the agent
// (which runs subagents), the app (cards, chat block, notebook) and the headless program.

// Subagent identifies one delegated task: ID is unique in the conversation (the parent's delegate_task
// call id, with "-<Index>" added when that id was used before: servers without call ids get numbered
// ids that repeat after a restart), CallID the delegate_task call id, Index its number in the
// conversation (1, 2, …), Task the task text as the model gave it.
type Subagent struct {
	ID     string
	CallID string
	Index  int
	Task   string
}

// Event kinds a parent agent emits (OnEvent) about its subagents:
//
//	EventSubagentStart  data Subagent              a child started
//	EventSubagentEvent  data SubagentEvent         one of the child's own events (text, thinking, tool,
//	                                               status, warning, image; not done/error/stopped)
//	EventSubagentEnd    data SubagentResult        the child ended (its answer went back to the parent)
const (
	EventSubagentStart = "subagent_start"
	EventSubagentEvent = "subagent_event"
	EventSubagentEnd   = "subagent_end"
)

// SubagentEvent is a child's event, forwarded by the parent.
type SubagentEvent struct {
	Sub  Subagent
	Kind string
	Data any
}

// SubagentResult is how a child ended: Outcome "done", "error" or "stopped"; Answer its final text (what
// the parent's tool call got, before clipping); Error the error text; Messages the child's messages
// without its system prompt; Usage its chat completions.
type SubagentResult struct {
	Sub      Subagent
	Outcome  string
	Answer   string
	Error    string
	Messages []Message
	Usage    []UsageEntry
}

type callKey struct{}

type callInfo struct {
	id  string
	sub *Subagent
}

// WithCall is ctx carrying the tool call id of the execute_* call being run and, in a child, its
// subagent. The agent sets it on the context it passes to Executor.Execute.
func WithCall(ctx context.Context, callID string, sub *Subagent) context.Context {
	return context.WithValue(ctx, callKey{}, callInfo{id: callID, sub: sub})
}

// CallFrom is what WithCall put on ctx: the call id ("" = none) and the subagent (nil = the main agent).
// Executors use it instead of CurrentCallID, which is wrong while several calls run at once.
func CallFrom(ctx context.Context) (callID string, sub *Subagent) {
	if ctx == nil {
		return "", nil
	}
	info, _ := ctx.Value(callKey{}).(callInfo)
	return info.id, info.sub
}
