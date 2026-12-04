package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

// G14 (owner T38): the app side of subagents. The agent runs up to MaxSubagents children at once and
// reports them through EventSubagentStart/Event/End from several goroutines; this file keeps one
// SubagentView per child (the chat block), the records the notebook saves, and the busy status.

// MaxSubagents is how many subagents the built-in agent runs at once.
const MaxSubagents = 3

// SubagentsWorking is the chat's status while subagents run.
const SubagentsWorking = "Subagents working…"

type subState struct {
	view   SubagentView
	record *notebook.SubagentRecord // set when the child ended (or was restored)
}

// restoreSubagents loads the records of a continued conversation.
func (c *Conversation) restoreSubagents(records []notebook.SubagentRecord) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.subs == nil {
		c.subs = map[string]*subState{}
	}
	for i := range records {
		rec := records[i]
		if rec.ID == "" || c.subs[rec.ID] != nil {
			continue
		}
		c.subs[rec.ID] = &subState{view: viewOfRecord(rec), record: &rec}
		c.subList = append(c.subList, rec.ID)
	}
}

// viewOfRecord is the block of a saved subagent (never running).
func viewOfRecord(rec notebook.SubagentRecord) SubagentView {
	v := SubagentView{ID: rec.ID, Index: rec.Index, Task: rec.Task, State: rec.State, Answer: rec.Answer}
	switch rec.State {
	case notebook.SubagentDone:
		v.Status = "Done."
	case notebook.SubagentFailed:
		v.Status = "Failed: " + rec.Error
	default:
		v.State, v.Status = SubagentStopped, "Stopped."
	}
	return v
}

// subagentRecords are the records to save, in start order. A child still running (the conversation is
// closing) is saved as stopped.
func (c *Conversation) subagentRecords() []notebook.SubagentRecord {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	var out []notebook.SubagentRecord
	for _, id := range c.subList {
		st := c.subs[id]
		switch {
		case st.record != nil:
			out = append(out, *st.record)
		case c.closed.Load():
			out = append(out, notebook.SubagentRecord{ID: id, Index: st.view.Index, Task: st.view.Task, State: notebook.SubagentStopped})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Index < out[j].Index }) // children start in any order
	return out
}

// workingStatus is the chat's status when it is busy but nothing waits: "Subagents working…" while a
// child runs.
func (c *Conversation) workingStatus() string {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	for _, st := range c.subs {
		if st.record == nil && st.view.State == SubagentRunning {
			return SubagentsWorking
		}
	}
	return "Working…"
}

// onSubagentEvent handles the three subagent kinds. Events of one child and of different children arrive
// concurrently; subMu keeps each view's updates and their emission in order.
func (c *Conversation) onSubagentEvent(kind string, data any) {
	waiting := c.hasPendingCards() // a card's "Waiting for you…" status stays (checked before subMu)
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.subs == nil {
		c.subs = map[string]*subState{}
	}
	switch kind {
	case agent.EventSubagentStart:
		sub, _ := data.(agent.Subagent)
		st := &subState{view: SubagentView{ID: sub.ID, Index: sub.Index, Task: sub.Task, State: SubagentRunning, Status: "Working…"}}
		if c.subs[sub.ID] == nil {
			c.subList = append(c.subList, sub.ID)
		}
		c.subs[sub.ID] = st
		c.emit(SubagentStarted{Sub: st.view})
		if !waiting {
			c.setBusy(true, SubagentsWorking)
		}
	case agent.EventSubagentEvent:
		ev, _ := data.(agent.SubagentEvent)
		st := c.subs[ev.Sub.ID]
		if st == nil || st.record != nil {
			return
		}
		v := &st.view
		switch ev.Kind {
		case "text":
			text, _ := ev.Data.(string)
			v.Text += text
			v.Status = "Writing…"
		case "thinking":
			v.Status = "Thinking…"
		case "status", "tool":
			text, _ := ev.Data.(string)
			if text != "" {
				v.Status = text
			}
		case "warning":
			text, _ := ev.Data.(string)
			v.Status = "Warning: " + text
		case "image":
			v.Status = "Looking…"
		default:
			return
		}
		c.emit(SubagentChanged{Sub: *v})
	case agent.EventSubagentEnd:
		res, _ := data.(agent.SubagentResult)
		st := c.subs[res.Sub.ID]
		if st == nil {
			st = &subState{view: SubagentView{ID: res.Sub.ID, Index: res.Sub.Index, Task: res.Sub.Task}}
			c.subs[res.Sub.ID] = st
			c.subList = append(c.subList, res.Sub.ID)
		}
		rec := notebook.SubagentRecord{ID: res.Sub.ID, CallID: res.Sub.CallID, Index: res.Sub.Index, Task: res.Sub.Task, Answer: res.Answer, Error: res.Error,
			Messages: rawMessages(agent.WithoutImages(res.Messages, "")), Usage: res.Usage}
		v := &st.view
		switch res.Outcome {
		case "done":
			rec.State = notebook.SubagentDone
			v.State, v.Status, v.Answer, v.Text = SubagentDone, "Done.", res.Answer, "" // the final text is the answer
		case "error":
			rec.State = notebook.SubagentFailed
			v.State, v.Status = SubagentFailed, "Failed: "+res.Error
		default:
			rec.State = notebook.SubagentStopped
			v.State, v.Status = SubagentStopped, "Stopped."
		}
		st.record = &rec
		c.mu.Lock()
		c.recordsDirty = true
		c.mu.Unlock()
		c.emit(SubagentChanged{Sub: *v})
		if res.Outcome != "stopped" && !waiting {
			running := false
			for _, other := range c.subs {
				running = running || other.record == nil
			}
			if running {
				c.setBusy(true, SubagentsWorking)
			} else {
				c.setBusy(true, "Working…")
			}
		}
	}
}

// SubagentLabel is "Subagent 2: <purpose>" (the desktop notification of a card that waits).
func SubagentLabel(index int, purpose string) string {
	return strings.TrimSpace(fmt.Sprintf("Subagent %d: %s", index, purpose))
}
