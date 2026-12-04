package agent

// G14 (owner T38): delegate_task. A child is a second Agent with its own messages; the parent runs the
// delegate_task calls of one assistant message concurrently (at most Options.MaxSubagents at once),
// forwards the children's events and usage, and answers each call with the child's final text.

import (
	"context"
	"fmt"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// MaxSubagentAnswerChars clips a subagent's final text in the parent's tool answer.
const MaxSubagentAnswerChars = 12000

// SubagentAddendum is appended to the parent's system prompt when Options.SubagentPrompt is nil.
const SubagentAddendum = "\n\nYou are a subagent: you work on one task delegated by the main assistant and cannot " +
	"delegate. Finish with a concise, complete answer for the main assistant (results, ids, file paths, what failed)."

// canDelegate: this agent offers delegate_task.
func (a *Agent) canDelegate() bool { return a.opts.MaxSubagents > 0 && a.opts.Subagent == nil }

// isDelegate: the call is a delegate_task call this agent runs itself.
func (a *Agent) isDelegate(call Message) bool {
	return a.canDelegate() && pyStr(asMap(call["function"])["name"]) == tools.DelegateToolName
}

// delegate runs one subagent for a delegate_task call and returns the tool answer.
func (a *Agent) delegate(ctx context.Context, callID string, index int, arguments map[string]any) string {
	task := strings.TrimSpace(argString(arguments, "task"))
	if task == "" {
		return "No task given. Call delegate_task again with a self-contained `task`."
	}
	text := task
	if extra := strings.TrimSpace(argString(arguments, "context")); extra != "" {
		text += "\n\nContext:\n" + extra
	}
	sub := Subagent{ID: a.uniqueSubagentID(callID, index), CallID: callID, Index: index, Task: task}
	result := a.runSubagent(ctx, sub, text)
	switch result.Outcome {
	case "done":
		answer := result.Answer
		if strings.TrimSpace(answer) == "" {
			answer = "(The subagent gave no final text.)"
		}
		return fmt.Sprintf("Subagent %d finished.\n\n%s", index, tools.ClipTo(answer, MaxSubagentAnswerChars))
	case "stopped":
		return "Not run: the user stopped the assistant."
	}
	return fmt.Sprintf("Subagent %d failed: %s", index, result.Error)
}

// uniqueSubagentID is the call id, or "<call id>-<index>" when a subagent of this conversation already has
// that id ("subagent-<index>" without a call id).
func (a *Agent) uniqueSubagentID(callID string, index int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.subIDs == nil {
		a.subIDs = map[string]bool{}
	}
	id := callID
	if id == "" || a.subIDs[id] {
		if callID == "" {
			id = fmt.Sprintf("subagent-%d", index)
		} else {
			id = fmt.Sprintf("%s-%d", callID, index)
		}
	}
	a.subIDs[id] = true
	return id
}

// runSubagent waits for a free slot, runs the child to its end and reports start/end events.
func (a *Agent) runSubagent(ctx context.Context, sub Subagent, text string) (result SubagentResult) {
	result = SubagentResult{Sub: sub, Outcome: "stopped"}
	select {
	case a.subSem <- struct{}{}:
		defer func() { <-a.subSem }()
	case <-ctx.Done():
		a.emit(EventSubagentStart, sub)
		a.emit(EventSubagentEnd, result)
		return result
	}
	a.emit(EventSubagentStart, sub)
	child := a.newChild(sub)
	outcome, errText := "", ""
	child.opts.OnEvent = func(kind string, data any) {
		switch kind {
		case "done":
			outcome = "done"
		case "error":
			outcome, errText = "error", fmt.Sprint(data)
		case "stopped":
			outcome = "stopped"
		default:
			a.emit(EventSubagentEvent, SubagentEvent{Sub: sub, Kind: kind, Data: data})
		}
	}
	child.onUsage = func(entry UsageEntry) {
		copied := make(UsageEntry, len(entry)+1)
		for k, v := range entry {
			copied[k] = v
		}
		copied["subagent"] = sub.Index
		a.mu.Lock()
		a.usage = append(a.usage, copied)
		a.mu.Unlock()
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				outcome, errText = "error", fmt.Sprintf("panic: %v", r)
			}
		}()
		child.sendFrom(ctx, text)
	}()
	messages := child.Messages()
	if len(messages) > 0 && messages[0]["role"] == "system" {
		messages = messages[1:]
	}
	result.Messages, result.Usage = messages, child.Usage()
	switch outcome {
	case "done":
		result.Outcome = "done"
		for i := len(messages) - 1; i >= 0; i-- {
			if m := messages[i]; m["role"] == "assistant" && len(toolCallsOf(m)) == 0 {
				result.Answer = MessageText(m["content"])
				break
			}
		}
	case "error":
		result.Outcome, result.Error = "error", errText
	default:
		result.Outcome = "stopped"
	}
	a.emit(EventSubagentEnd, result)
	return result
}

// newChild makes the child agent: the parent's client, model, vision, auto-run mode and attachments, and
// the same executor and hub; no lessons, no developer mode, no further children.
func (a *Agent) newChild(sub Subagent) *Agent {
	a.mu.Lock()
	model, vision, autoRun := a.model, a.vision, a.autoRun
	attachments := append([]string(nil), a.attachments...)
	a.mu.Unlock()
	prompt := a.opts.SystemPrompt + SubagentAddendum
	if a.opts.SubagentPrompt != nil {
		prompt = a.opts.SubagentPrompt(sub)
	}
	o := a.opts
	o.Client, o.Model, o.Vision, o.AutoRun = a.client, model, vision, autoRun
	o.SystemPrompt = prompt
	o.Developer, o.Lessons, o.ReportAPIBug = false, nil, nil
	o.MaxSubagents, o.SubagentPrompt, o.Subagent = 0, nil, &sub
	o.OnEvent = nil
	child := New(o)
	child.mu.Lock()
	for _, path := range attachments {
		child.attach(path)
	}
	child.mu.Unlock()
	return child
}

// sendFrom runs a turn of a child on text; its context derives from the parent's, so the parent's Cancel
// (or the end of its turn) ends the child.
func (a *Agent) sendFrom(parent context.Context, text string) {
	a.cancelMu.Lock()
	ctx, cancel := context.WithCancel(parent)
	a.cancelFn = cancel
	a.cancelled.Store(false)
	a.cancelMu.Unlock()
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if parent.Err() != nil {
			a.cancelled.Store(true)
		}
	})
	defer stop()
	a.mu.Lock()
	a.busy = true
	a.messages = append(a.messages, Message{"role": "user", "content": text})
	a.mu.Unlock()
	a.run(ctx)
}
