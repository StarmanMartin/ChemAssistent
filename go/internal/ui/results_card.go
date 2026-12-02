package ui

import (
	"strconv"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtksource"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/resultview"
)

// CardHandle is what a card's buttons call; *app.Card is one.
type CardHandle interface {
	Run(code string)
	Reject(reason string)
	Cancel()
}

// requestCard is app.py's RequestCard: one snippet, editable until the user runs or rejects it.
// Its output goes below it in its tab (setResult). All state comes from app.CardView snapshots.
type requestCard struct {
	*gtk.Box
	handle CardHandle
	number int
	state  string

	view    *gtksource.View
	buffer  *gtksource.Buffer
	actions *gtk.Box
	reason  *gtk.Entry
	run     *gtk.Button
	status  *gtk.Label
	spinner *gtk.Spinner
	cancel  *gtk.Button
	badge   *gtk.Label
	head    *gtk.Label // the purpose

	page      *gtk.Paned // the tab's content: this card on top, the result below
	resultSet bool
	decided   bool // Run or Reject was clicked; the state follows with the next snapshot
	// tab parts
	dot      *gtk.Label
	closeBtn *gtk.Button
}

func newRequestCard(v app.CardView, handle CardHandle) *requestCard {
	c := &requestCard{Box: newBox(gtk.ORIENTATION_VERTICAL, 8), handle: handle, number: v.Number, state: v.State}
	addClass(c.Box, "request-card")
	addClass(c.Box, v.State)

	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	head.PackStart(newLabel("#"+strconv.Itoa(v.Number), "dim", false, false), false, false, 0)
	c.head = newLabel(v.Purpose, "request-purpose", true, false)
	head.PackStart(c.head, true, true, 0)
	if v.Tag != "" {
		head.PackEnd(newLabel(v.Tag, "request-target", false, false), false, false, 0)
	}
	if v.AutoBadge != "" {
		// PackEnd: goes left of the time below.
		head.PackEnd(newLabel(v.AutoBadge, "dim", false, false), false, false, 0)
	}
	head.PackEnd(newLabel(v.Time, "dim", false, false), false, false, 0)
	c.PackStart(head, false, false, 0)

	c.view = gtksource.NewView(nil)
	c.buffer = c.view.Buffer()
	lang := "python3"
	if v.Language == "json" {
		lang = "json"
	}
	if !c.buffer.SetLanguage(lang) && lang == "python3" {
		c.buffer.SetLanguage("python")
	}
	c.buffer.SetStyleScheme("oblivion")
	c.view.SetOptions(true, 4, false)
	c.buffer.SetText(v.Code)
	c.view.SetMonospace(true)
	c.view.SetWrapMode(gtk.WRAP_NONE)
	c.view.SetLeftMargin(6)
	c.view.SetTopMargin(4)
	c.view.SetBottomMargin(4)
	addClass(c.view, "request-code")
	c.view.SetEditable(v.Editable)
	c.view.Connect("key-press-event", func(_ *glib.Object, ev *gdk.Event) bool {
		key := gdk.EventKeyNewFromEvent(ev)
		if (key.KeyVal() == gdk.KEY_Return || key.KeyVal() == gdk.KEY_KP_Enter) && key.State()&uint(gdk.CONTROL_MASK) != 0 {
			c.onRun()
			return true
		}
		return false
	})
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
	scroller.SetShadowType(gtk.SHADOW_IN)
	lines := 1
	for _, r := range v.Code {
		if r == '\n' {
			lines++
		}
	}
	scroller.SetMinContentHeight(min(max(lines, 3), 22)*17 + 10)
	scroller.Add(c.view)
	c.PackStart(scroller, false, false, 0)

	c.actions = newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	c.reason, _ = gtk.EntryNew()
	c.reason.SetHExpand(true)
	c.reason.SetPlaceholderText("Reason for rejecting (optional, sent to the assistant)")
	c.reason.Connect("activate", func() { c.onReject() })
	c.actions.PackStart(c.reason, true, true, 0)
	reject, _ := gtk.ButtonNewWithLabel("Reject")
	addClass(reject, "destructive-action")
	reject.Connect("clicked", func() { c.onReject() })
	c.actions.PackStart(reject, false, false, 0)
	c.run, _ = gtk.ButtonNewWithLabel(v.RunLabel)
	addClass(c.run, "suggested-action")
	c.run.SetTooltipText(v.RunTooltip + " (Ctrl+Enter in the editor)")
	c.run.Connect("clicked", func() { c.onRun() })
	c.actions.PackStart(c.run, false, false, 0)
	c.PackStart(c.actions, false, false, 0)

	statusRow := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	c.spinner, _ = gtk.SpinnerNew()
	c.spinner.SetNoShowAll(true)
	statusRow.PackStart(c.spinner, false, false, 0)
	c.status = newLabel(v.Status, "request-status", true, false)
	statusRow.PackStart(c.status, true, true, 0)
	c.cancel, _ = gtk.ButtonNewWithLabel("Cancel")
	c.cancel.SetNoShowAll(true)
	c.cancel.Connect("clicked", func() {
		if c.handle != nil {
			c.handle.Cancel()
		}
	})
	statusRow.PackEnd(c.cancel, false, false, 0)
	c.PackStart(statusRow, false, false, 0)

	c.actions.ShowAll()
	c.actions.SetNoShowAll(true)
	c.apply(v)
	return c
}

// code is the editor's content.
func (c *requestCard) code() string { return c.buffer.Text() }

// onRun is the Run button / Ctrl+Enter: the editor's content runs (the model's code when unchanged).
func (c *requestCard) onRun() {
	if c.decided || c.state != app.StateWaiting || resultview.Strip(c.code()) == "" {
		return
	}
	c.lock()
	if c.handle != nil {
		c.handle.Run(c.code())
	}
}

// onReject is the Reject button / Enter in the reason field.
func (c *requestCard) onReject() {
	if c.decided || c.state != app.StateWaiting {
		return
	}
	c.lock()
	if c.handle != nil {
		reason, _ := c.reason.GetText()
		c.handle.Reject(reason)
	}
}

func (c *requestCard) lock() {
	c.decided = true
	c.view.SetEditable(false)
	c.actions.Hide()
}

// apply shows a snapshot: the state class, the status line, the buttons, the editor.
func (c *requestCard) apply(v app.CardView) {
	if sc, err := c.GetStyleContext(); err == nil {
		sc.RemoveClass(c.state)
		sc.AddClass(v.State)
	}
	c.state = v.State
	c.status.SetText(v.Status)
	c.view.SetEditable(v.Editable)
	c.actions.SetVisible(v.Actions)
	c.spinner.SetVisible(v.Running)
	if v.Running {
		c.spinner.Start()
	} else {
		c.spinner.Stop()
	}
	c.cancel.SetVisible(v.Running)
}
