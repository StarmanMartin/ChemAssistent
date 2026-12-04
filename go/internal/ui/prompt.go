package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/markdown"
)

// The prompt page: "Ask Chemotion", the entry with the paperclip, the hint, an error line and the
// recent conversations (app.py _build_prompt).

func (w *Window) buildPrompt() gtk.IWidget {
	box := newBox(gtk.ORIENTATION_VERTICAL, 8)
	addClass(box, "prompt-box")
	box.SetBorderWidth(4)

	head := newBox(gtk.ORIENTATION_HORIZONTAL, 10)
	if png, err := PanelIconPNG(28); err == nil {
		if pb := pixbufFromPNG(png); pb != nil {
			if img, err := gtk.ImageNewFromPixbuf(pb); err == nil {
				head.PackStart(img, false, false, 0)
			}
		}
	}
	head.PackStart(newLabel("Ask Chemotion", "prompt-heading", false, false), false, false, 0)
	head.PackEnd(iconButton("emblem-system-symbolic", "Settings", w.openSettings), false, false, 0)
	box.PackStart(head, false, false, 0)

	w.entry, _ = gtk.EntryNew()
	w.entry.SetWidthChars(56)
	w.entry.SetPlaceholderText("e.g. “Which samples are in my collection Main Test?”")
	w.entry.Connect("activate", func() { w.submit() })
	inputHooks.items, inputHooks.sent = w.app.SentMessages, w.app.NoteSent
	w.promptWalk = newInputWalk()
	w.entry.Connect("changed", w.promptWalk.edited)
	w.entry.Connect("key-press-event", func(_ *gtk.Entry, ev *gdk.Event) bool {
		return w.promptHistoryKey(gdk.EventKeyNewFromEvent(ev))
	})
	w.app.LoadSentHistory(nil)  // read the saved messages in the background now
	gtkx.DragDestUnset(w.entry) // the entry has its own drop handling (it inserts the URIs as text)
	w.promptAtt = NewAttachments(func() { w.entry.GrabFocus() })
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	attach := w.promptAtt.Button()
	attach.SetVAlign(gtk.ALIGN_CENTER)
	row.PackStart(attach, false, false, 0)
	row.PackStart(w.entry, true, true, 0)
	box.PackStart(row, false, false, 0)
	box.PackStart(w.promptAtt, false, false, 0)
	w.promptAtt.AcceptDrops(box)

	w.hint = newLabel("", "prompt-hint", true, false)
	box.PackStart(w.hint, false, false, 0)
	w.errLabel = newLabel("", "prompt-error", true, false)
	w.errLabel.SetNoShowAll(true)
	box.PackStart(w.errLabel, false, false, 0)

	w.recent = newBox(gtk.ORIENTATION_VERTICAL, 4)
	w.recent.PackStart(newLabel("Recent conversations", "prompt-hint", false, false), false, false, 0)
	w.recentList, _ = gtk.ListBoxNew()
	addClass(w.recentList, "recent-list")
	w.recentList.SetSelectionMode(gtk.SELECTION_NONE)
	w.recentList.Connect("row-activated", func(_ *gtk.ListBox, r *gtk.ListBoxRow) {
		if id := w.recentIDs[r.Native()]; id != "" {
			w.Resume(id)
		}
	})
	w.recent.PackStart(w.recentList, false, false, 0)
	box.PackStart(w.recent, false, false, 0)

	outer := newBox(gtk.ORIENTATION_HORIZONTAL, 0)
	outer.PackStart(box, true, true, 0)
	// Dragging the prompt by its background (WPG13.6): the labels have no window of their own, so their
	// presses reach this box; the entry, buttons and list rows take theirs.
	drag, _ := gtk.EventBoxNew()
	drag.AddEvents(int(gdk.BUTTON_PRESS_MASK))
	drag.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
		b := gdk.EventButtonNewFromEvent(ev)
		return w.promptPress(uint(b.Button()), int(b.XRoot()), int(b.YRoot()), b.Time())
	})
	drag.Add(outer)
	return drag
}

// promptMoveHook replaces the window move in tests.
var promptMoveHook func(button uint)

// promptPress starts moving the window when the primary button goes down on the prompt's background.
func (w *Window) promptPress(button uint, rootX, rootY int, ts uint32) bool {
	if button != uint(gdk.BUTTON_PRIMARY) {
		return false
	}
	if promptMoveHook != nil {
		promptMoveHook(button)
		return true
	}
	w.beginMove(button, rootX, rootY, ts)
	return true
}

// promptHistoryKey: Up/Down in the prompt's entry walk through the sent messages.
func (w *Window) promptHistoryKey(k *gdk.EventKey) bool {
	key := k.KeyVal()
	if (key != gdk.KEY_Up && key != gdk.KEY_Down && key != gdk.KEY_KP_Up && key != gdk.KEY_KP_Down) ||
		gdk.ModifierType(k.State())&(gdk.SHIFT_MASK|gdk.CONTROL_MASK|gdk.MOD1_MASK|gdk.SUPER_MASK) != 0 {
		return false
	}
	up := key == gdk.KEY_Up || key == gdk.KEY_KP_Up
	current, _ := w.entry.GetText()
	text, ok := w.promptWalk.step(up, current)
	if !ok {
		return up && w.promptWalk.h.Walking()
	}
	w.promptWalk.moving = true
	w.entry.SetText(text)
	w.entry.SetPosition(-1)
	w.promptWalk.moving = false
	return true
}

// OpenPrompt shows the prompt centered on the work area and focuses its entry.
func (w *Window) OpenPrompt() {
	hint, width := w.app.PromptHint()
	w.hint.SetText(hint)
	if width > 0 {
		w.win.SetDefaultSize(width, -1)
		w.entry.SetWidthChars(max(30, width/11))
	}
	w.win.ShowAll()
	w.errLabel.Hide()
	w.fillRecent()
	w.center()
	w.presentNow()
	w.entry.GrabFocus()
}

// center puts the window in the middle of the work area, a third from the top (not on Wayland, which
// ignores client positions).
func (w *Window) center() {
	area := workArea()
	if onWayland() || area.GetWidth() == 0 {
		w.win.SetPosition(gtk.WIN_POS_CENTER)
		return
	}
	_, width := w.win.GetPreferredWidth()
	_, height := w.win.GetPreferredHeight()
	w.win.Move(area.GetX()+(area.GetWidth()-width)/2, area.GetY()+(area.GetHeight()-height)/3)
}

func (w *Window) fillRecent() {
	for _, r := range w.recentRows {
		w.recentList.Remove(r)
	}
	w.recentRows = nil
	w.recentIDs = map[uintptr]string{}
	items := w.app.Recent()
	for _, item := range items {
		item := item
		row, _ := gtk.ListBoxRowNew()
		line := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
		line.PackStart(icon("document-open-recent-symbolic"), false, false, 0)
		title := newLabel(item.Title, "recent-title", false, false)
		title.SetEllipsize(pango.ELLIPSIZE_END)
		line.PackStart(title, true, true, 0)
		switch item.Job {
		case "job finished":
			line.PackStart(newLabel(item.Job, "request-target", false, false), false, false, 0)
		case "job running":
			line.PackStart(newLabel(item.Job, "dim", false, false), false, false, 0)
		}
		line.PackStart(newLabel(item.Age, "dim", false, false), false, false, 0)
		line.PackStart(iconButton("user-trash-symbolic", "Delete from the history", func() { w.forget(item.ID) }), false, false, 0)
		row.Add(line)
		row.SetTooltipText(item.Tooltip)
		w.recentList.Add(row)
		w.recentIDs[row.Native()] = item.ID
		w.recentRows = append(w.recentRows, row)
	}
	if len(items) > 0 {
		w.recent.ShowAll()
	} else {
		w.recent.Hide()
	}
}

func (w *Window) forget(id string) {
	if err := w.app.Forget(id); err != nil {
		w.showError("Could not delete it: " + err.Error())
	}
	w.fillRecent()
	w.entry.GrabFocus()
}

// showError puts a problem under the prompt (it stays there; the settings button helps).
func (w *Window) showError(text string) {
	w.errLabel.SetText(text)
	w.errLabel.Show()
	w.entry.GrabFocus()
}

// SetPromptText types into the prompt (tests, the binary's screenshots).
func (w *Window) SetPromptText(text string) { w.entry.SetText(text) }

// PromptError is the text of the error line ("" = hidden).
func (w *Window) PromptError() string {
	if !w.errLabel.GetVisible() {
		return ""
	}
	t, _ := w.errLabel.GetText()
	return t
}

// Attachments of the prompt page.
func (w *Window) PromptAttachments() *Attachments { return w.promptAtt }

// Submit is Enter in the prompt: empty = an empty conversation, else a new one with the text and the
// attached files.
func (w *Window) Submit() { w.submit() }

func (w *Window) submit() {
	text, _ := w.entry.GetText()
	text = markdown.Strip(text)
	if text == "" && len(w.promptAtt.Paths) == 0 {
		w.StartEmpty() // Enter on an empty prompt: the conversation view, nothing asked yet
		return
	}
	w.promptWalk.sent(text)
	w.startConversation(app.StartOptions{Text: text, Attachments: append([]string(nil), w.promptAtt.Paths...)})
}
