package ui

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

// G14 round 2: a tab gets the app's subagent events: the block with its card inside, the texts, the
// ending; a card waiting in a background tab is announced with the subagent's name.
func TestTabShowsSubagentEvents(t *testing.T) {
	pw := newPanelWindow(t, map[string]any{"zones": map[string]any{"left": []any{"explorer"}, "center": []any{"conversation"},
		"bottom": []any{"details"}}, "sizes": map[string]any{"left": 0.2, "bottom": 0.1}})
	var mu sync.Mutex
	var notices []string
	pw.opts.NotifyCard = func(conv, purpose string) {
		mu.Lock()
		notices = append(notices, purpose)
		mu.Unlock()
	}
	pw.startEmpty(t)
	first := pw.Active()
	pw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(pw.Tabs()) == 2 })
	pumpFor(300 * time.Millisecond)
	tab := first // a background tab now
	tab.handle(app.Title{Text: "Count in both collections"})
	tab.handle(app.UserMessage{Text: "Count the samples and the reactions of both collections"})
	tab.handle(app.Busy{Busy: true, Status: app.SubagentsWorking})
	one := app.SubagentView{ID: "call_d1", Index: 1, Task: "Count the samples in AIExamples/Main Test", State: app.SubagentRunning, Status: "Working…"}
	two := app.SubagentView{ID: "call_d2", Index: 2, Task: "Count the reactions in AIExamples/Main Test", State: app.SubagentRunning, Status: "Working…"}
	tab.handle(app.SubagentStarted{Sub: one})
	tab.handle(app.SubagentStarted{Sub: two})
	one.Text, one.Status = "I will list the samples with a read-only query first.", "Writing…"
	tab.handle(app.SubagentChanged{Sub: one})
	c1 := waitingView(1, "List the samples", "result = [s.name for s in collection.samples]")
	c1.Subagent = "call_d1"
	c2 := waitingView(2, "List the reactions", "result = [r.name for r in collection.reactions]")
	c2.Subagent = "call_d2"
	tab.handle(app.CardAdded{Card: c1, Present: true})
	tab.handle(app.CardAdded{Card: c2, Present: true})
	pumpFor(300 * time.Millisecond)
	b1, b2 := tab.chat.Subagent("call_d1"), tab.chat.Subagent("call_d2")
	if b1 == nil || b2 == nil || len(b1.members) != 1 || len(b2.members) != 1 || !b1.expander.GetExpanded() {
		t.Fatal("two blocks with a card each, open")
	}
	if tab.Waiting() != 2 {
		t.Errorf("waiting %d", tab.Waiting())
	}
	mu.Lock()
	got := strings.Join(notices, "|")
	mu.Unlock()
	if got != "Subagent 1: List the samples|Subagent 2: List the reactions" {
		t.Errorf("notices %q", got)
	}
	pw.SelectTab(tab)
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "round2-1-two-subagents-waiting")

	for _, v := range []*app.CardView{&c1, &c2} {
		v.State, v.Status, v.Actions, v.Editable = app.StateDone, "Ran in 0.3 s.", false, false
		v.Result = &app.CardResult{OK: true, Stdout: "12\n"}
		tab.handle(app.CardChanged{Card: *v})
	}
	one.State, one.Status, one.Text, one.Answer = app.SubagentDone, "Done.", "", "There are **12** samples."
	two.State, two.Status, two.Answer = app.SubagentDone, "Done.", "There are **3** reactions."
	tab.handle(app.SubagentChanged{Sub: one})
	tab.handle(app.SubagentChanged{Sub: two})
	tab.handle(app.Text{Delta: "Both collections: 12 samples and 3 reactions."})
	tab.handle(app.Busy{})
	pumpFor(400 * time.Millisecond)
	if b1.expander.GetExpanded() || b2.expander.GetExpanded() || b1.spinner.GetVisible() || !b1.answer.GetVisible() || tab.Waiting() != 0 {
		t.Error("finished blocks are collapsed with their answer")
	}
	b1.expander.SetExpanded(true)
	pw.shot(t, "round2-2-subagents-finished")
}

// A saved conversation with subagents comes back with collapsed, read-only blocks (real history, real app).
func TestResumeShowsSavedSubagents(t *testing.T) {
	pw := newPanelWindow(t, map[string]any{"zones": map[string]any{"left": []any{"explorer"}, "center": []any{"conversation"},
		"bottom": []any{"details"}}, "sizes": map[string]any{"left": 0.2, "bottom": 0.1}})
	done, f := true, 0.4
	cards := []notebook.Card{{Number: 1, CallID: "c-1", Subagent: "call_d1", Turn: 1, Purpose: "List the samples", RawPurpose: "List the samples",
		Target: "chemotion", Language: "python", Time: "10:15:02", State: "done", Status: "Ran in 0.4 s.", Decision: "run", DurationS: &f, OK: &done,
		Code: "result = 12", Stdout: "12\n", Result: json.RawMessage(`12`)}}
	recs := []notebook.SubagentRecord{
		{ID: "call_d1", Index: 1, Task: "Count the samples", State: notebook.SubagentDone, Answer: "There are **12** samples."},
		{ID: "call_d2", Index: 2, Task: "Count the reactions", State: notebook.SubagentStopped}}
	msgs := []map[string]any{
		{"role": "user", "content": "Count both"},
		{"role": "assistant", "content": "", "tool_calls": []any{
			map[string]any{"id": "call_d1", "type": "function", "function": map[string]any{"name": "delegate_task", "arguments": `{"task":"Count the samples"}`}},
			map[string]any{"id": "call_d2", "type": "function", "function": map[string]any{"name": "delegate_task", "arguments": `{"task":"Count the reactions"}`}}}},
		{"role": "tool", "tool_call_id": "call_d1", "content": "Subagent 1 finished.\n\nThere are 12 samples."},
		{"role": "tool", "tool_call_id": "call_d2", "content": "Not run: the user stopped the assistant."},
		{"role": "assistant", "content": "12 samples; the reactions were not counted."}}
	if _, err := history.SaveWith("dddd1414", "Count both", pw.env.Config.AIModel, msgs, nil, "api", "",
		history.Extras{Cards: cards, Subagents: recs}); err != nil {
		t.Fatal(err)
	}
	pw.OpenPrompt()
	pumpFor(100 * time.Millisecond)
	pw.Resume("dddd1414")
	pumpUntil(t, "the conversation page", func() bool { return pw.Expanded() })
	pumpUntil(t, "ShowSaved", func() bool { return !pw.Active().Loading() })
	pumpFor(500 * time.Millisecond)
	var blocks []gtk.IWidget
	walk(pw.Chat(), func(w gtk.IWidget) {
		if wd, ok := w.(interface {
			GetStyleContext() (*gtk.StyleContext, error)
		}); ok {
			if sc, err := wd.GetStyleContext(); err == nil && sc.HasClass("subagent-block") {
				blocks = append(blocks, w)
			}
		}
	})
	if len(blocks) != 2 {
		t.Fatalf("%d blocks", len(blocks))
	}
	for i, b := range blocks { // the block's own expander is its first one: collapsed
		var head *gtk.Expander
		walk(b, func(w gtk.IWidget) {
			if e, ok := w.(*gtk.Expander); ok && head == nil {
				head = e
			}
		})
		if head == nil || head.GetExpanded() {
			t.Errorf("block %d is not collapsed", i+1)
		}
	}
	texts := strings.Join(labelTexts(pw.Chat()), "\n")
	for _, want := range []string{"There are 12 samples.", "Stopped.", "List the samples"} {
		if !strings.Contains(texts, want) {
			t.Errorf("no %q in %q", want, texts)
		}
	}
	walk(blocks[0], func(w gtk.IWidget) {
		if e, ok := w.(*gtk.Expander); ok {
			e.SetExpanded(true)
		}
	})
	pw.shot(t, "round2-3-resumed-with-subagents")
}
