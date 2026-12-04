package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
)

func subView(id string, index int, task, state string) app.SubagentView {
	return app.SubagentView{ID: id, Index: index, Task: task, State: state}
}

// G14: the subagent block is shown, updated, collapses when it ended, takes its cards and opens for a
// waiting one.
func TestSubagentBlock(t *testing.T) {
	gtkTest(t)
	chat, err := NewChatPanel(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetDefaultSize(820, 760)
	win.Add(chat)
	win.ShowAll()
	shot := os.Getenv("CHEMASSISTENT_SHOT_DIR")
	snap := func(name string) {
		pumpFor(400 * time.Millisecond)
		if shot == "" {
			return
		}
		_ = os.MkdirAll(shot, 0o755)
		if gw, err := win.GetWindow(); err == nil {
			if err := gtkx.WindowPNG(gw, filepath.Join(shot, name+".png")); err != nil {
				t.Error(err)
			}
		}
	}
	pumpFor(300 * time.Millisecond)

	chat.AddUser("Count the samples and the reactions of both collections", nil, nil)
	v1 := subView("call_d1", 1, "Count the samples in the collection AIExamples/Main Test and report how many there are\nand their names", app.SubagentRunning)
	v1.Text = "I will **list** the collection first."
	chat.AddSubagent(v1)
	v2 := subView("call_d2", 2, "Count the reactions", app.SubagentRunning)
	chat.AddSubagent(v2)
	b1, b2 := chat.Subagent("call_d1"), chat.Subagent("call_d2")
	if b1 == nil || b2 == nil || !b1.expander.GetExpanded() || !b1.spinner.GetVisible() || labelText(b1.status) != "Running…" {
		t.Fatal("running blocks are open with a spinner")
	}
	if labelText(b1.title) != "· Count the samples in the collection AIExamples/Main Test and report how many there are and their names" {
		t.Errorf("title %q", labelText(b1.title))
	}
	if !b1.text.GetVisible() || b2.text.GetVisible() || b1.answer.GetVisible() {
		t.Error("text only when there is some, no answer yet")
	}

	// a card of subagent 1 goes into its block and opens it (it waits); a card of the main agent does not
	b1.expander.SetExpanded(false)
	cv := waitingView(1, "List the samples", "result = 1")
	cv.Subagent = "call_d1"
	chat.AddCard(app.CardAdded{Card: cv, Handle: nil}, false)
	main := waitingView(2, "Main agent's card", "print(2)")
	chat.AddCard(app.CardAdded{Card: main}, false)
	pumpFor(100 * time.Millisecond)
	c1, c2 := chat.Card(1), chat.Card(2)
	if c1 == nil || c2 == nil || len(b1.members) != 1 || len(b2.members) != 0 {
		t.Fatalf("cards %v %v, members %d/%d", c1, c2, len(b1.members), len(b2.members))
	}
	parent, _ := c1.GetParent()
	if parent.ToWidget().Native() != b1.cards.Native() {
		t.Error("the card is not inside the block")
	}
	if p, _ := c2.GetParent(); p.ToWidget().Native() != chat.list.Native() {
		t.Error("the main card must stay in the chat list")
	}
	if !b1.expander.GetExpanded() {
		t.Error("a waiting card opens its block")
	}
	chat.UpdateCard(waitingView(1, "x", "x")) // (a repeated snapshot is harmless)
	snap("g14b-1-running-block-waiting-card")

	// the card was decided and ran: the block ends done -> collapses; a waiting card would keep it open
	done := cv
	done.State, done.Status, done.Actions, done.Editable = app.StateDone, "Ran in 0.4 s.", false, false
	chat.UpdateCard(done)
	end1 := v1
	end1.State, end1.Status, end1.Answer = app.SubagentDone, "Done.", "There are **12** samples: A, B, C."
	chat.UpdateSubagent(end1)
	if b1.expander.GetExpanded() || b1.spinner.GetVisible() || !b1.answer.GetVisible() || labelText(b1.status) != "Done." {
		t.Errorf("done: expanded %v spinner %v answer %v", b1.expander.GetExpanded(), b1.spinner.GetVisible(), b1.answer.GetVisible())
	}
	b1.expander.SetExpanded(true) // the user opens it; a repeated snapshot must not close it again
	chat.UpdateSubagent(end1)
	if !b1.expander.GetExpanded() {
		t.Error("collapse happens once")
	}
	// subagent 2 ends while its card still waits: stays open; failed stays open as well
	cv2 := waitingView(3, "Count", "print(1)")
	cv2.Subagent = "call_d2"
	chat.AddCard(app.CardAdded{Card: cv2}, false)
	b2.expander.SetExpanded(false)
	end2 := v2
	end2.State = app.SubagentDone
	chat.UpdateSubagent(end2)
	if !b2.expander.GetExpanded() {
		t.Error("a block with a waiting card stays open")
	}
	// an unknown update creates the block; a card for an unknown block goes to the chat
	chat.UpdateSubagent(subView("late", 3, "Late", app.SubagentFailed))
	if chat.Subagent("late") == nil || !chat.Subagent("late").expander.GetExpanded() {
		t.Error("UpdateSubagent of an unknown id adds a block (a failed one is open)")
	}
	stray := waitingView(4, "Stray", "x")
	stray.Subagent = "nobody"
	chat.AddCard(app.CardAdded{Card: stray}, false)
	if p, _ := chat.Card(4).GetParent(); p.ToWidget().Native() != chat.list.Native() {
		t.Error("a card of an unknown subagent goes into the chat")
	}
}

// The read-only form: items of kind "subagent" and AddSubagentReplay.
func TestSubagentReplay(t *testing.T) {
	gtkTest(t)
	chat, err := NewChatPanel(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cv := waitingView(1, "List", "result = 1")
	cv.State, cv.Status, cv.Actions, cv.Editable, cv.Subagent = app.StateDone, "Ran.", false, false, "call_d1"
	sub := subView("call_d1", 1, "Count samples", app.SubagentDone)
	sub.Answer = "12 samples"
	items := []replay.Item{
		{Kind: "user", Text: "go"},
		{Kind: "subagent", Sub: &sub, SubCards: []app.CardView{cv}},
		{Kind: "subagent"}, // without a record: nothing
		{Kind: "assistant", Text: "Done."},
	}
	if replay.Chunk(items) != 4 {
		t.Errorf("chunk %d", replay.Chunk(items))
	}
	chat.Replay(items)
	var blocks []*subagentBlock
	for _, it := range items {
		for _, w := range chat.replayWidgets(it) {
			if b, ok := w.(*subagentBlock); ok {
				blocks = append(blocks, b)
			}
		}
	}
	if len(blocks) != 1 {
		t.Fatalf("%d blocks", len(blocks))
	}
	b := blocks[0]
	card := b.members[0]
	if b.expander.GetExpanded() || b.spinner.GetVisible() || card.actions.GetVisible() || card.view.GetEditable() || !b.answer.GetVisible() {
		t.Error("replayed block: collapsed, no spinner, read-only card, answer shown")
	}
	if len(chat.cards) != 0 || len(chat.subagents) != 0 {
		t.Error("a replay registers no live cards or blocks")
	}
	if shot := os.Getenv("CHEMASSISTENT_SHOT_DIR"); shot != "" { // the finished block, collapsed and open
		win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
		win.SetDefaultSize(820, 420)
		shotChat, _ := NewChatPanel(nil, nil)
		win.Add(shotChat)
		win.ShowAll()
		shotChat.AddUser("Count the samples and the reactions", nil, nil)
		first := shotChat.AddSubagentReplay(sub, []app.CardView{cv})
		two := subView("call_d2", 2, "Count the reactions of AIExamples/Main Test", app.SubagentDone)
		two.Answer = "There are **3** reactions."
		shotChat.AddSubagentReplay(two, nil)
		first.expander.SetExpanded(true)
		pumpFor(500 * time.Millisecond)
		_ = os.MkdirAll(shot, 0o755)
		if gw, err := win.GetWindow(); err == nil {
			if err := gtkx.WindowPNG(gw, filepath.Join(shot, "g14b-2-finished-blocks.png")); err != nil {
				t.Error(err)
			}
		}
	}
	running := subView("r", 2, "Interrupted", app.SubagentRunning)
	chat.AddSubagentReplay(running, nil)
	if labelText(replaySubagent(running, nil).status) != "Stopped." {
		t.Error("a saved subagent is never shown as running")
	}
}
