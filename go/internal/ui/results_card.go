package ui

import (
	"strconv"
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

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

// requestCard is app.py's RequestCard as a block of the chat (G10): a collapsible card whose header
// shows the state dot, number, purpose and status and whose body holds the code (editable until the
// user runs or rejects it), the Run/Reject buttons, the status line and, once it ran, the result page
// below the code. All state comes from app.CardView snapshots. A card of a saved conversation is the same
// widget without buttons (Editable and Actions are false in its view).
type requestCard struct {
	*gtk.Box
	handle CardHandle
	number int
	state  string

	expander *gtk.Expander
	body     *gtk.Box
	view     *gtksource.View
	buffer   *gtksource.Buffer
	actions  *gtk.Box
	reason   *gtk.Entry
	run      *gtk.Button
	status   *gtk.Label
	spinner  *gtk.Spinner
	cancel   *gtk.Button

	tag        *gtk.Label // the header's target tag ("chemotion · tool"); nil without one
	dot        *gtk.Label // the header's state dot
	headStatus *gtk.Label // the header's short status

	resultSet bool
	decided   bool // Run or Reject was clicked; the state follows with the next snapshot
}

// newRequestCard builds the card; expanded says whether the body is open (waiting cards are; auto-run
// cards and replayed ones start collapsed).
func newRequestCard(v app.CardView, handle CardHandle, expanded bool) *requestCard {
	c := &requestCard{Box: newBox(gtk.ORIENTATION_VERTICAL, 0), handle: handle, number: v.Number, state: v.State}
	addClass(c.Box, "request-card")
	addClass(c.Box, "inline-card")
	addClass(c.Box, v.State)
	if v.Effect == "destructive" {
		addClass(c.Box, "destructive")
	}

	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	c.dot = newLabel("●", "tab-state", false, false)
	head.PackStart(c.dot, false, false, 0)
	head.PackStart(newLabel("#"+strconv.Itoa(v.Number), "dim", false, false), false, false, 0)
	purpose := newLabel(v.Purpose, "request-purpose", false, false)
	purpose.SetEllipsize(pango.ELLIPSIZE_END)
	head.PackStart(purpose, true, true, 0)
	head.SetTooltipText(v.Purpose)
	head.PackEnd(newLabel(v.Time, "dim", false, false), false, false, 0)
	if v.AutoBadge != "" {
		head.PackEnd(newLabel(v.AutoBadge, "dim", false, false), false, false, 0)
	}
	if v.Tag != "" {
		tag := newLabel(v.Tag, "request-target", false, false)
		if v.Effect == "destructive" { // G18: a chemotion_ tool that deletes or transfers data
			addClass(tag, "request-destructive")
			tag.SetTooltipText("This tool deletes or transfers data: it is never run without your confirmation.")
		}
		c.tag = tag
		head.PackEnd(tag, false, false, 0)
	}
	c.headStatus = newLabel("", "dim", false, false)
	c.headStatus.SetEllipsize(pango.ELLIPSIZE_END)
	c.headStatus.SetMaxWidthChars(40)
	head.PackEnd(c.headStatus, false, false, 0)
	head.ShowAll()
	c.expander, _ = gtk.ExpanderNew("")
	c.expander.SetLabelWidget(head)
	c.expander.SetExpanded(expanded)
	c.PackStart(c.expander, false, false, 0)

	c.body = newBox(gtk.ORIENTATION_VERTICAL, 8)
	c.body.SetMarginTop(8)
	c.expander.Add(c.body)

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
	c.body.PackStart(scroller, false, false, 0)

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
	c.body.PackStart(c.actions, false, false, 0)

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
	c.body.PackStart(statusRow, false, false, 0)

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
	c.headStatus.SetText(firstStatusLine(v.Status))
	if sc, err := c.dot.GetStyleContext(); err == nil {
		for _, st := range resultview.States {
			sc.RemoveClass(st)
		}
		sc.AddClass(v.State)
	}
	c.dot.SetTooltipText(resultview.DotTooltip(v.State))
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

// firstStatusLine is the part of the status that fits the header (the whole text is in the body).
func firstStatusLine(status string) string {
	line, _, _ := strings.Cut(status, "\n")
	return line
}

// setResult puts the result page below the code (once: a card runs once).
func (c *requestCard) setResult(v app.CardView) {
	if c.resultSet || v.Result == nil {
		return
	}
	c.resultSet = true
	content := resultContent(resultview.BuildPage(v.Result))
	content.ShowAll()
	c.body.PackStart(content, false, false, 0)
}
