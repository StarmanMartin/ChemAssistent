package ui

import (
	"strconv"
	"sync"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/markdown"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
)

// NewConversationTitle is the tab's title until the first message names the conversation.
const NewConversationTitle = "New conversation"

// TabTitleChars: a tab's title is ellipsized beyond this many characters.
const TabTitleChars = 24

// Tab is one open conversation in the main window: its chat (with the code cards and their results
// inline), its links and its tab label (title, busy spinner, number of cards waiting, close button).
// The app delivers the conversation's events to sink from any goroutine; they are shown one at a time
// on the main thread.
type Tab struct {
	w        *Window
	conv     *app.Conversation
	chat     *ChatPanel
	links    *linksBox
	label    *tabLabel
	page     *gtk.Box // the notebook page: the chat with the token line below it
	tokens   *tokenLine
	notebook *notebookLink // the conversation's notebook, next to the token line

	title      string
	loading    bool // a continued conversation is being laid out (ShowSaved comes after the window grew)
	closed     bool
	cardStates map[int]string
	subIndex   map[string]int // G14: subagent ID -> its number (notifications)
	confirm    *closeConfirm  // the open "still working" question, nil without one

	queueMu   sync.Mutex
	queue     []app.Event
	scheduled bool
}

// tabLabel is the notebook tab: spinner, title, "· n" for cards waiting, close button.
type tabLabel struct {
	box     *gtk.Box
	spinner *gtk.Spinner
	title   *gtk.Label
	badge   *gtk.Label
	close   *gtk.Button
}

func newTab(w *Window) *Tab {
	return &Tab{w: w, cardStates: map[int]string{}, subIndex: map[string]int{}, links: newLinksBox()}
}

// Conversation is the tab's conversation.
func (t *Tab) Conversation() *app.Conversation { return t.conv }

// Chat is the tab's chat panel.
func (t *Tab) Chat() *ChatPanel { return t.chat }

// Title is the text of the tab's label.
func (t *Tab) Title() string { return t.label.titleText() }

// Waiting is the number of cards that wait for the user.
func (t *Tab) Waiting() int {
	n := 0
	for _, state := range t.cardStates {
		if state == app.StateWaiting {
			n++
		}
	}
	return n
}

// Busy reports whether the tab shows its spinner.
func (t *Tab) Busy() bool { return t.label.spinner.GetVisible() }

// Loading reports whether the saved conversation is still being laid out.
func (t *Tab) Loading() bool { return t.loading }

// Closed reports whether the tab was closed.
func (t *Tab) Closed() bool { return t.closed }

// build makes the chat and the label (conv is set).
func (t *Tab) build() {
	chat, err := NewChatPanel(t.send, t.stop)
	if err != nil {
		panic(err) // GTK could not make a box: nothing works then
	}
	t.chat = chat
	t.tokens = newTokenLine()
	t.notebook = newNotebookLink()
	t.page = newBox(gtk.ORIENTATION_VERTICAL, 0)
	t.page.PackStart(chat, true, true, 0)
	// the line under the conversation: the notebook link next to the token line, both on the right
	bottom := newBox(gtk.ORIENTATION_HORIZONTAL, 0)
	bottom.PackEnd(t.tokens.label, false, false, 0)
	bottom.PackEnd(t.notebook.button, false, false, 0)
	t.page.PackStart(bottom, false, false, 0)
	t.label = newTabLabel(func() { t.w.requestCloseTab(t) })
	t.setTitle(t.conv.Title())
}

func newTabLabel(onClose func()) *tabLabel {
	l := &tabLabel{box: newBox(gtk.ORIENTATION_HORIZONTAL, 4)}
	l.spinner, _ = gtk.SpinnerNew()
	l.spinner.SetNoShowAll(true)
	l.box.PackStart(l.spinner, false, false, 0)
	l.title = newLabel("", "", false, false)
	l.title.SetEllipsize(pango.ELLIPSIZE_END)
	l.title.SetMaxWidthChars(TabTitleChars)
	l.box.PackStart(l.title, true, true, 0)
	l.badge = newLabel("", "tab-badge", false, false)
	l.badge.SetNoShowAll(true)
	l.box.PackStart(l.badge, false, false, 0)
	l.close = iconButton("window-close-symbolic", "Close this conversation (it stays in the history)", onClose)
	l.box.PackStart(l.close, false, false, 0)
	l.box.ShowAll()
	l.spinner.Hide()
	l.badge.Hide()
	return l
}

func (l *tabLabel) titleText() string {
	s, _ := l.title.GetText()
	return s
}

// setTitle shows the conversation's title in the tab (and the window's title when this tab is the
// active one).
func (t *Tab) setTitle(title string) {
	t.title = title
	text := title
	if text == "" {
		text = NewConversationTitle
	}
	t.label.title.SetText(text)
	t.label.title.SetWidthChars(min(len([]rune(text)), TabTitleChars)) // else the tab shrinks to "…"
	t.label.box.SetTooltipText(text)
	if t.w.Active() == t {
		t.w.updateWindowTitle()
	}
}

// setBusy shows the spinner while the agent works.
func (t *Tab) setBusy(busy bool) {
	t.label.spinner.SetVisible(busy)
	if busy {
		t.label.spinner.Start()
	} else {
		t.label.spinner.Stop()
	}
}

// updateWaiting refreshes the badge ("· 2") and the window's urgency hint.
func (t *Tab) updateWaiting() {
	n := t.Waiting()
	t.label.badge.SetVisible(n > 0)
	t.label.badge.SetText("· " + strconv.Itoa(n))
	t.label.badge.SetTooltipText(strconv.Itoa(n) + " waiting for your confirmation")
	t.w.updateUrgency()
}

// --- events ----------------------------------------------------------------------------------------

// sink is the conversation's Sink: events from any goroutine go into a queue that one idle callback
// drains on the main thread, in order.
func (t *Tab) sink(e app.Event) {
	t.queueMu.Lock()
	t.queue = append(t.queue, e)
	schedule := !t.scheduled
	t.scheduled = true
	t.queueMu.Unlock()
	if schedule {
		glib.IdleAdd(func() bool {
			t.queueMu.Lock()
			batch := t.queue
			t.queue, t.scheduled = nil, false
			t.queueMu.Unlock()
			for _, e := range batch {
				if !t.closed && !t.w.closed {
					t.handle(e)
				}
			}
			return false
		})
	}
}

// handle shows one event (main thread).
func (t *Tab) handle(e app.Event) {
	chat, w := t.chat, t.w
	if chat == nil {
		return
	}
	active := w.Active() == t
	switch e := e.(type) {
	case app.Title:
		t.setTitle(e.Text)
	case app.UserMessage:
		chat.AddUser(e.Text, e.Attachments, e.Selected)
	case app.Text:
		chat.StreamText(e.Delta)
	case app.Busy:
		chat.SetBusy(e.Busy, e.Status)
		t.setBusy(e.Busy)
	case app.Note:
		var actions []Action
		for _, a := range e.Actions {
			a := a
			actions = append(actions, Action{Label: a.Label, Callback: func() { w.runAction(t, a) }})
		}
		chat.AddNote(e.Text, e.Icon, e.CSS, actions...)
	case app.ClearActions:
		chat.ClearActions()
	case app.ImageNote:
		chat.AddImage(e.Summary, e.Data, e.Path)
	case app.CardAdded:
		chat.AddCard(e, active)
		t.cardStates[e.Card.Number] = e.Card.State
		t.updateWaiting()
		if e.Card.Actions && e.Card.State == app.StateWaiting && (!active || !w.win.IsActive()) && w.opts.NotifyCard != nil {
			purpose := e.Card.Purpose
			if e.Card.Subagent != "" { // G14: say whose card it is
				if idx, ok := t.subIndex[e.Card.Subagent]; ok {
					purpose = app.SubagentLabel(idx, purpose)
				}
			}
			w.opts.NotifyCard(t.conv.ID(), purpose) // T33: the user is not looking at it
		}
	case app.SubagentStarted:
		t.subIndex[e.Sub.ID] = e.Sub.Index
		chat.AddSubagent(e.Sub)
	case app.SubagentChanged:
		t.subIndex[e.Sub.ID] = e.Sub.Index
		chat.UpdateSubagent(e.Sub)
	case app.CardChanged:
		chat.UpdateCard(e.Card)
		t.cardStates[e.Card.Number] = e.Card.State
		t.updateWaiting()
	case app.LinkAdded:
		t.notebook.Offer(e.Link)
		if t.links.Add(e.Link) && active {
			w.hdr.setLinks(t.links)
		}
	case app.UsageChanged:
		t.tokens.Set(e)
	case app.RatingOffer:
		index := e.Index
		conv := t.conv
		chat.AddRating(func(value int) { conv.Rate(index, value) }, e.Value)
	case app.TurnEnded:
		// the status line and Send/Stop follow Busy; nothing else to do
	case app.Replay:
		chat.Replay(replayItems(e.Replayer))
	case app.FocusInput:
		chat.FocusInput()
	case app.ModelsView:
		if active {
			w.hdr.setModels(e)
		}
	case app.ModelSwitched:
		if active {
			w.hdr.setModelLabel(e.Label)
		}
	case app.RunModeChanged:
		if active {
			w.hdr.setRunMode(e.Mode)
		}
	case app.JobsMenu:
		if active {
			w.hdr.setJobs(e)
		}
	case app.Closed:
	}
}

// stop is the Stop button.
func (t *Tab) stop() { t.conv.Cancel() }

// send is the ChatPanel's onSend.
func (t *Tab) send(text string, attachments []string) {
	text = markdown.Strip(text)
	selected := t.chat.SelectedTexts()
	if !t.conv.Send(app.SendOptions{Text: text, Attachments: attachments, Selected: selected}) {
		// a turn runs, the history is still loading or the conversation is closed: give it back
		t.chat.SetInputText(text)
		t.chat.Attachments().Attach(attachments)
	}
}

// replayItems takes everything the Replayer has (the ChatPanel chunks it itself and shows "Show earlier
// messages") and maps it to the panel's items.
func replayItems(r *app.Replayer) []replay.Item {
	var all []replay.Item
	for r.Remaining() > 0 {
		chunk := r.Next()
		if len(chunk) == 0 {
			break
		}
		items := make([]replay.Item, 0, len(chunk)+len(all))
		for _, it := range chunk {
			items = append(items, replay.Item{Kind: it.Kind, Text: it.Text, Paths: it.Paths, Selected: it.Selected,
				Icon: it.Icon, CSS: it.CSS, Card: it.Card, Sub: it.Sub, SubCards: it.SubCards})
		}
		all = append(items, all...)
	}
	return all
}

// --- the window's tabs ---------------------------------------------------------------------------------

// Tabs are the open tabs, left to right.
func (w *Window) Tabs() []*Tab { return append([]*Tab(nil), w.tabList...) }

// Active is the selected tab, nil before the first conversation.
func (w *Window) Active() *Tab {
	if w.tabs == nil {
		return nil
	}
	n := w.tabs.GetCurrentPage()
	if n < 0 {
		return nil
	}
	page, err := w.tabs.GetNthPage(n)
	if err != nil || page == nil {
		return nil
	}
	return w.byPage[page.ToWidget().Native()]
}

func (w *Window) tabFor(id string) *Tab {
	if id == "" {
		return nil
	}
	for _, t := range w.tabList {
		if t.conv.ID() == id && !t.closed {
			return t
		}
	}
	return nil
}

// addTab appends the tab's page and selects it.
func (w *Window) addTab(t *Tab) {
	w.tabList = append(w.tabList, t)
	w.byPage[t.page.ToWidget().Native()] = t
	t.chat.SetSelection(w.selection)
	t.page.ShowAll()
	// before the "+" pseudo page, which stays last
	n := w.tabs.InsertPage(t.page, t.label.box, w.tabs.GetNPages()-1)
	w.tabs.SetTabReorderable(t.page, true)
	w.tabs.SetCurrentPage(n)
	w.tabSelected(t)
}

// SelectTab shows the tab.
func (w *Window) SelectTab(t *Tab) {
	if t == nil || t.closed {
		return
	}
	if n := w.tabs.PageNum(t.page); n >= 0 {
		w.tabs.SetCurrentPage(n)
	}
	w.tabSelected(t)
}

// tabSelected: t is the visible tab now: the app's active conversation, the header's content, the title.
func (w *Window) tabSelected(t *Tab) {
	if t == nil || t.closed {
		return
	}
	w.lastTab = t
	w.app.SetCurrent(t.conv)
	w.hdr.bind(t.conv, t.links)
	// t's title, not Active()'s: "switch-page" runs before the notebook changes its current page.
	w.win.SetTitle(app.WindowTitle(t.conv.Title()))
	w.updateUrgency()
	glib.IdleAdd(func() bool {
		if !w.closed && !t.closed && !t.loading && w.Active() == t {
			t.chat.FocusInput()
		}
		return false
	})
}

// closeTab closes one conversation (saved in the history); the last one closes the window.
func (w *Window) closeTab(t *Tab) {
	if t.closed {
		return
	}
	t.closed = true
	t.conv.Close()
	for i, other := range w.tabList {
		if other == t {
			w.tabList = append(w.tabList[:i:i], w.tabList[i+1:]...)
			break
		}
	}
	delete(w.byPage, t.page.ToWidget().Native())
	if len(w.tabList) == 0 {
		w.Close()
		return
	}
	if n := w.tabs.PageNum(t.page); n >= 0 {
		w.tabs.RemovePage(n)
	}
	w.leavePlus()
	w.tabSelected(w.Active())
	w.updateUrgency()
}

func (w *Window) updateWindowTitle() {
	if t := w.Active(); t != nil {
		w.win.SetTitle(app.WindowTitle(t.conv.Title()))
	}
}

// updateUrgency asks for attention while a card waits in any tab and the window is not in front.
func (w *Window) updateUrgency() {
	if w.closed {
		return
	}
	waiting := 0
	for _, t := range w.tabList {
		waiting += t.Waiting()
	}
	w.win.SetUrgencyHint(waiting > 0 && !w.win.IsActive())
}

// insertMention is the Explorer's "Mention in message": into the selected tab's input.
func (w *Window) insertMention(text string) {
	if c := w.Chat(); c != nil {
		c.InsertMention(text)
	}
}

// --- closing a busy tab (T34) ---------------------------------------------------------------------------

// closeConfirm is the question under a busy tab's close button.
type closeConfirm struct {
	pop        *gtk.Popover
	stop, keep *gtk.Button
}

// requestCloseTab is the tab's close button: an idle tab closes at once, one that is still working asks
// first (closing stops the assistant and rejects the cards that wait).
func (w *Window) requestCloseTab(t *Tab) {
	if t.closed {
		return
	}
	if !t.conv.Working() && !t.chat.Busy() {
		w.closeTab(t)
		return
	}
	if t.confirm != nil {
		t.confirm.pop.Popup()
		return
	}
	c := &closeConfirm{}
	c.pop, _ = gtk.PopoverNew(t.label.close)
	c.pop.SetModal(false) // stays until answered (a modal one closes when the window loses the focus)
	box := newBox(gtk.ORIENTATION_VERTICAL, 8)
	box.SetBorderWidth(10)
	box.PackStart(newLabel("This conversation is still working.\nStop it and close the tab? Waiting code is rejected; the conversation stays in the history.", "", true, false), false, false, 0)
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	row.SetHAlign(gtk.ALIGN_END)
	c.keep, _ = gtk.ButtonNewWithLabel("Keep open")
	c.stop, _ = gtk.ButtonNewWithLabel("Stop and close")
	addClass(c.stop, "destructive-action")
	row.PackStart(c.keep, false, false, 0)
	row.PackStart(c.stop, false, false, 0)
	box.PackStart(row, false, false, 0)
	box.ShowAll()
	c.pop.Add(box)
	c.keep.Connect("clicked", func() {
		c.pop.Popdown()
	})
	c.stop.Connect("clicked", func() {
		c.pop.Popdown()
		t.confirm = nil
		glib.IdleAdd(func() bool { w.closeTab(t); return false })
	})
	t.confirm = c
	c.pop.Popup()
}
