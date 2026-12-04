package ui

import (
	"strconv"
	"strings"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// subagentBlock is a subagent's place in the chat (G14, T38): a framed, collapsible box whose head reads
// "↳ Subagent N · <task>" with a spinner while it runs and its status on the right. Inside: what it has
// written so far, its code cards (the same widgets as the main agent's) and, once it ended, its answer.
// It is open while the subagent runs or a card of it waits for the user, and closes by itself when it
// ended successfully (once; the user may open it again). All state comes from app.SubagentView snapshots.
type subagentBlock struct {
	*gtk.Box
	id    string
	state string

	expander *gtk.Expander
	spinner  *gtk.Spinner
	status   *gtk.Label
	title    *gtk.Label
	text     *gtk.Label
	cards    *gtk.Box
	answer   *gtk.Label

	members []*requestCard
	ended   bool // the collapse at the end happened

	rendered      string
	renderPending bool
}

// newSubagentBlock builds the block for v (a running one starts open, an ended one collapsed).
func newSubagentBlock(v app.SubagentView) *subagentBlock {
	b := &subagentBlock{Box: newBox(gtk.ORIENTATION_VERTICAL, 0), id: v.ID}
	addClass(b.Box, "subagent-block")

	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	head.PackStart(newLabel("↳ Subagent "+strconv.Itoa(v.Index), "subagent-name", false, false), false, false, 0)
	b.title = newLabel("", "dim", false, false)
	b.title.SetEllipsize(pango.ELLIPSIZE_END)
	head.PackStart(b.title, true, true, 0)
	b.spinner, _ = gtk.SpinnerNew()
	b.spinner.SetNoShowAll(true)
	head.PackEnd(b.spinner, false, false, 0)
	b.status = newLabel("", "dim", false, false)
	b.status.SetEllipsize(pango.ELLIPSIZE_END)
	b.status.SetMaxWidthChars(40)
	head.PackEnd(b.status, false, false, 0)
	head.ShowAll()
	b.expander, _ = gtk.ExpanderNew("")
	b.expander.SetLabelWidget(head)
	b.PackStart(b.expander, false, false, 0)

	body := newBox(gtk.ORIENTATION_VERTICAL, 6)
	body.SetMarginTop(6)
	b.expander.Add(body)
	b.text = answerLabel()
	b.text.SetNoShowAll(true)
	body.PackStart(b.text, false, false, 0)
	b.cards = newBox(gtk.ORIENTATION_VERTICAL, 4)
	body.PackStart(b.cards, false, false, 0)
	b.answer = answerLabel()
	b.answer.SetNoShowAll(true)
	body.PackStart(b.answer, false, false, 0)

	b.expander.SetExpanded(v.State == app.SubagentRunning)
	b.apply(v)
	return b
}

// oneLine is the task as the head shows it: whitespace collapsed (the label ellipsizes the rest).
func oneLine(task string) string { return strings.Join(strings.Fields(task), " ") }

// apply shows a snapshot.
func (b *subagentBlock) apply(v app.SubagentView) {
	if sc, err := b.GetStyleContext(); err == nil {
		sc.RemoveClass(b.state)
		sc.AddClass(v.State)
	}
	b.state = v.State
	b.title.SetText("· " + oneLine(v.Task))
	b.title.SetTooltipText(v.Task)
	status := v.Status
	if status == "" {
		status = map[string]string{app.SubagentRunning: "Running…", app.SubagentDone: "Done.",
			app.SubagentFailed: "Failed.", app.SubagentStopped: "Stopped."}[v.State]
	}
	b.status.SetText(status)
	b.status.SetTooltipText(status)
	running := v.State == app.SubagentRunning
	b.spinner.SetVisible(running)
	if running {
		b.spinner.Start()
	} else {
		b.spinner.Stop()
	}
	b.setText(v.Text, running)
	if strings.TrimSpace(v.Answer) != "" {
		SetMarkdown(b.answer, v.Answer)
		b.answer.Show()
	} else {
		b.answer.Hide()
	}
	switch {
	case running:
		b.expander.SetExpanded(true)
	case !b.ended:
		b.ended = true
		// A card that still waits keeps the block open; so does a failure (the user wants to see why).
		b.expander.SetExpanded(b.waiting() || v.State == app.SubagentFailed)
	}
}

// setText shows what the subagent has written, re-rendered at most every renderDelayMS while it streams.
// Once it ended the answer says it all, so a finished block shows the text only when it has no answer.
func (b *subagentBlock) setText(text string, running bool) {
	if strings.TrimSpace(text) == "" {
		b.rendered = ""
		b.text.Hide()
		return
	}
	b.rendered = text
	b.text.Show()
	if !running {
		SetMarkdown(b.text, text)
		return
	}
	if !b.renderPending {
		b.renderPending = true
		glib.TimeoutAdd(renderDelayMS, func() bool {
			b.renderPending = false
			SetMarkdown(b.text, b.rendered)
			return false
		})
	}
}

// waiting: one of the block's cards waits for the user's decision.
func (b *subagentBlock) waiting() bool {
	for _, c := range b.members {
		if c.state == app.StateWaiting {
			return true
		}
	}
	return false
}

// addCard puts a card into the block; one that waits opens the block.
func (b *subagentBlock) addCard(c *requestCard) {
	b.members = append(b.members, c)
	b.cards.PackStart(c, false, false, 0)
	c.ShowAll()
	if c.state == app.StateWaiting {
		b.expander.SetExpanded(true)
	}
}

// --- ChatPanel -------------------------------------------------------------------------------------

// AddSubagent shows the block of a new subagent (cards whose CardView.Subagent is v.ID go into it). A
// block that exists is updated instead.
func (c *ChatPanel) AddSubagent(v app.SubagentView) {
	if b := c.subagents[v.ID]; b != nil {
		b.apply(v)
		return
	}
	if c.answer != nil {
		c.render()
	}
	c.answer = nil
	b := newSubagentBlock(v)
	c.subagents[v.ID] = b
	c.add(b)
}

// UpdateSubagent shows the block's new state, status, text or answer (the whole view); an unknown
// subagent gets its block.
func (c *ChatPanel) UpdateSubagent(v app.SubagentView) {
	if b := c.subagents[v.ID]; b != nil {
		b.apply(v)
		return
	}
	c.AddSubagent(v)
}

// Subagent is the live block with this ID (tests); nil when there is none.
func (c *ChatPanel) Subagent(id string) *subagentBlock { return c.subagents[id] }

// AddSubagentReplay shows a finished subagent of a saved conversation at the end of the chat: the block
// collapsed with its cards read-only (as Replay shows them). Replay items of kind "subagent" build the
// same widget.
func (c *ChatPanel) AddSubagentReplay(v app.SubagentView, cards []app.CardView) *subagentBlock {
	c.answer = nil
	b := replaySubagent(v, cards)
	c.add(b)
	return b
}

// replaySubagent is the read-only block of a saved subagent.
func replaySubagent(v app.SubagentView, cards []app.CardView) *subagentBlock {
	if v.State == app.SubagentRunning || v.State == "" { // a saved subagent is never running
		v.State = app.SubagentStopped
	}
	b := newSubagentBlock(v)
	for _, cv := range cards {
		cv := cv
		card := newRequestCard(cv, nil, false)
		card.setResult(cv)
		b.addCard(card)
	}
	b.expander.SetExpanded(v.State == app.SubagentFailed)
	return b
}
