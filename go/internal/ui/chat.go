package ui

import (
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/markdown"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

const (
	renderDelayMS = 60 // a streamed answer is re-rendered at most this often
	defaultIcon   = "document-open-symbolic"
	defaultCSS    = "dim"
)

// Action is a button below a note (Retry, Change model…, Open settings).
type Action struct {
	Label    string
	Callback func()
}

// SelectionItem is one element of the Explorer's selection (ExplorerPanel.describe()).
type SelectionItem struct {
	Text  string // the mention text sent with messages
	Label string
	Icon  string
}

// ChatPanel is the conversation with the agent: messages, a status line, the input with
// attached files and folders (button or drag and drop). All methods run on the GTK main
// thread (use Run from other goroutines).
type ChatPanel struct {
	*gtk.Box
	onSend func(text string, attachments []string)

	list     *gtk.Box
	follower *BottomFollower
	spinner  *gtk.Spinner
	status   *gtk.Label
	input    *gtk.TextView
	walk     inputWalk // Up/Down through the sent messages (T36)
	send     *gtk.Button
	stop     *gtk.Button
	chips    *Attachments
	busy     bool

	cards         map[int]*requestCard      // the live cards of this conversation, by number
	subagents     map[string]*subagentBlock // the subagents' blocks (G14), by ID
	answer        *gtk.Label                // the assistant message being streamed
	answerText    string
	renderPending bool
	actions       []*gtk.Button // AddNote's action buttons, until the next message

	// replay: the saved items not shown yet and the button that shows more.
	earlier       []replay.Item
	earlierButton *gtk.Button

	selection        []SelectionItem
	selectionLeftOut bool
	selectionChip    *gtk.Box
}

// NewChatPanel builds the panel. onSend(text, attachments) is called for Send/Enter, onStop
// for the Stop button.
func NewChatPanel(onSend func(text string, attachments []string), onStop func()) (*ChatPanel, error) {
	box, err := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	if err != nil {
		return nil, err
	}
	c := &ChatPanel{Box: box, onSend: onSend, cards: map[int]*requestCard{}, subagents: map[string]*subagentBlock{}}

	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	c.list = newBox(gtk.ORIENTATION_VERTICAL, 10)
	c.list.SetBorderWidth(14)
	scroller.Add(c.list)
	c.follower = NewBottomFollower(scroller)
	c.PackStart(scroller, true, true, 0)

	statusRow := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	statusRow.SetBorderWidth(6)
	statusRow.SetMarginStart(8)
	c.spinner, _ = gtk.SpinnerNew()
	statusRow.PackStart(c.spinner, false, false, 0)
	c.status = newLabel("", defaultCSS, false, false)
	c.status.SetEllipsize(pango.ELLIPSIZE_END)
	statusRow.PackStart(c.status, true, true, 0)
	c.PackStart(statusRow, false, false, 0)

	c.selectionChip = newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	addClass(c.selectionChip, "attachment-chip")
	c.selectionChip.SetHAlign(gtk.ALIGN_START)
	c.selectionChip.SetMarginStart(10)
	c.selectionChip.SetMarginEnd(10)
	c.selectionChip.SetMarginBottom(4)
	c.selectionChip.SetNoShowAll(true)
	c.PackStart(c.selectionChip, false, false, 0)

	c.chips = NewAttachments(c.FocusInput)
	c.chips.SetMarginStart(10)
	c.chips.SetMarginEnd(10)
	c.PackStart(c.chips, false, false, 0)

	inputRow := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	inputRow.SetBorderWidth(10)
	inputRow.SetMarginTop(0)
	inputRow.PackStart(c.chips.Button(), false, false, 0)
	c.input, _ = gtk.TextViewNew()
	c.input.SetWrapMode(gtk.WRAP_WORD_CHAR)
	c.input.SetLeftMargin(8)
	c.input.SetRightMargin(8)
	c.input.SetTopMargin(6)
	c.input.SetBottomMargin(6)
	addClass(c.input, "chat-input")
	c.walk = newInputWalk()
	if buf, err := c.input.GetBuffer(); err == nil {
		buf.Connect("changed", c.walk.edited)
	}
	c.input.Connect("key-press-event", func(_ *gtk.TextView, ev *gdk.Event) bool {
		k := gdk.EventKeyNewFromEvent(ev)
		if c.historyKey(k) {
			return true
		}
		if (k.KeyVal() == gdk.KEY_Return || k.KeyVal() == gdk.KEY_KP_Enter) &&
			gdk.ModifierType(k.State())&gdk.SHIFT_MASK == 0 {
			c.doSend()
			return true
		}
		return false
	})
	inputScroller, _ := gtk.ScrolledWindowNew(nil, nil)
	inputScroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	inputScroller.SetShadowType(gtk.SHADOW_IN)
	inputScroller.SetMinContentHeight(56)
	inputScroller.SetMaxContentHeight(180)
	inputScroller.SetPropagateNaturalHeight(true)
	inputScroller.Add(c.input)
	inputRow.PackStart(inputScroller, true, true, 0)

	c.send, _ = gtk.ButtonNewWithLabel("Send")
	addClass(c.send, "suggested-action")
	c.send.SetTooltipText("Send (Enter; Shift+Enter for a new line)")
	c.send.SetVAlign(gtk.ALIGN_END)
	c.send.Connect("clicked", func() { c.doSend() })
	inputRow.PackStart(c.send, false, false, 0)
	c.stop, _ = gtk.ButtonNewWithLabel("Stop")
	addClass(c.stop, "destructive-action")
	c.stop.SetTooltipText("Stop the assistant (Esc)")
	c.stop.SetVAlign(gtk.ALIGN_END)
	c.stop.SetNoShowAll(true)
	c.stop.Connect("clicked", func() {
		if onStop != nil {
			onStop()
		}
	})
	inputRow.PackStart(c.stop, false, false, 0)
	c.PackStart(inputRow, false, false, 0)

	c.chips.AcceptDrops(c)
	// The text view has its own drop handling (it inserts the URIs as text).
	gtkx.DragDestUnset(c.input)
	return c, nil
}

// FocusInput puts the keyboard focus into the input.
func (c *ChatPanel) FocusInput() { c.input.GrabFocus() }

// InputText is the text typed so far.
func (c *ChatPanel) InputText() string {
	buf, _ := c.input.GetBuffer()
	s, _ := buf.GetText(buf.GetStartIter(), buf.GetEndIter(), false)
	return s
}

// SetInputText replaces the input's text.
func (c *ChatPanel) SetInputText(text string) {
	buf, _ := c.input.GetBuffer()
	buf.SetText(text)
}

// inputHooks are the app's side of the input history: the sent messages (newest first) and the note of
// a message that was just sent. Set when the window is built; nil = no history.
var inputHooks struct {
	items func() []string
	sent  func(text string)
}

// inputWalk is one input field's Up/Down walk: the history walker and the flag that tells the walk's own
// text changes from the user's edits (which end the walk).
type inputWalk struct {
	h      *uilogic.InputHistory
	moving bool
}

func newInputWalk() inputWalk { return inputWalk{h: uilogic.NewInputHistory(nil)} }

// edited is the buffer's/entry's "changed": a change the walk did not make ends the walk.
func (k *inputWalk) edited() {
	if !k.moving {
		k.h.Reset()
	}
}

// step takes one step back (up) or forward; ok = the text to show. The messages are fetched when a
// walk starts.
func (k *inputWalk) step(up bool, current string) (string, bool) {
	if up {
		if !k.h.Walking() && inputHooks.items != nil {
			k.h.SetItems(inputHooks.items())
		}
		return k.h.Prev(current)
	}
	return k.h.Next()
}

// sent ends the walk and tells the app what was sent.
func (k *inputWalk) sent(text string) {
	k.h.Reset()
	if inputHooks.sent != nil && strings.TrimSpace(text) != "" {
		inputHooks.sent(text)
	}
}

// historyKey: Up on the first display line / Down on the last one walks through the sent messages
// (else the text view moves the cursor as usual). True = handled.
func (c *ChatPanel) historyKey(k *gdk.EventKey) bool {
	key := k.KeyVal()
	if (key != gdk.KEY_Up && key != gdk.KEY_Down && key != gdk.KEY_KP_Up && key != gdk.KEY_KP_Down) ||
		gdk.ModifierType(k.State())&(gdk.SHIFT_MASK|gdk.CONTROL_MASK|gdk.MOD1_MASK|gdk.SUPER_MASK) != 0 {
		return false
	}
	up := key == gdk.KEY_Up || key == gdk.KEY_KP_Up
	buf, _ := c.input.GetBuffer()
	cursor := buf.GetIterAtMark(buf.GetInsert())
	// Display (wrapped) lines: the first one ends where the buffer's start moves to the end of its
	// display line, the last one starts where the buffer's end moves back to the start of its display
	// line. (Not GetIterLocation: gotk3's wrapper fails Go's checkptr under -race.)
	if up {
		firstEnd := buf.GetStartIter()
		if !c.input.StartsDisplayLine(firstEnd) || !firstEnd.EndsLine() {
			c.input.ForwardDisplayLineEnd(firstEnd)
		}
		if cursor.Compare(firstEnd) > 0 {
			return false // not on the first line
		}
	} else {
		lastStart := buf.GetEndIter()
		if !c.input.StartsDisplayLine(lastStart) {
			c.input.BackwardDisplayLineStart(lastStart)
		}
		if cursor.Compare(lastStart) < 0 {
			return false // not on the last line
		}
	}
	text, ok := c.walk.step(up, c.InputText())
	if !ok {
		return up && c.walk.h.Walking() // at the oldest: stay
	}
	c.walk.moving = true
	buf.SetText(text)
	buf.PlaceCursor(buf.GetEndIter())
	c.walk.moving = false
	return true
}

// Attachments are the chips above the input (the app attaches and takes paths through them).
func (c *ChatPanel) Attachments() *Attachments { return c.chips }

// Busy reports whether the panel shows the Stop button.
func (c *ChatPanel) Busy() bool { return c.busy }

// --- the Explorer's selection -------------------------------------------------------------

// SetSelection says what the Explorer has selected; it goes with each message while shown.
func (c *ChatPanel) SetSelection(items []SelectionItem) {
	c.selection = append([]SelectionItem(nil), items...)
	c.selectionLeftOut = false
	c.updateSelectionChip()
}

// SelectedTexts are the mention texts that go with the next message ([] when left out).
func (c *ChatPanel) SelectedTexts() []string {
	if c.selectionLeftOut {
		return nil
	}
	out := make([]string, len(c.selection))
	for i, item := range c.selection {
		out[i] = item.Text
	}
	return out
}

func (c *ChatPanel) leaveOutSelection() {
	c.selectionLeftOut = true
	c.updateSelectionChip()
	c.FocusInput()
}

func (c *ChatPanel) updateSelectionChip() {
	chip := c.selectionChip
	chip.GetChildren().Foreach(func(item any) {
		if w, ok := item.(*gtk.Widget); ok {
			chip.Remove(w)
		}
	})
	texts := c.SelectedTexts()
	if len(texts) == 0 {
		chip.Hide()
		return
	}
	first := c.selection[0]
	iconName, text := "edit-select-all-symbolic", first.Label
	if len(c.selection) == 1 {
		iconName = first.Icon
		if iconName == "" {
			iconName = "folder-symbolic"
		}
	} else {
		text = intString(len(c.selection)) + " selected in the Explorer"
	}
	chip.PackStart(icon(iconName), false, false, 0)
	name := newLabel(text, "", false, false)
	name.SetEllipsize(pango.ELLIPSIZE_MIDDLE)
	name.SetMaxWidthChars(48)
	chip.PackStart(name, false, false, 0)
	chip.PackStart(iconButton("window-close-symbolic", "Leave it out of the next messages", c.leaveOutSelection), false, false, 0)
	chip.SetTooltipText("Goes with your messages: the assistant works on it unless you say otherwise.\n\n" +
		strings.Join(texts, "\n"))
	chip.GetChildren().Foreach(func(item any) {
		if w, ok := item.(*gtk.Widget); ok {
			w.ShowAll()
		}
	})
	chip.Show()
}

// InsertMention inserts the Explorer's "Mention in message" text at the cursor, set off from
// the words around it by spaces.
func (c *ChatPanel) InsertMention(text string) {
	buf, _ := c.input.GetBuffer()
	cursor := buf.GetIterAtMark(buf.GetInsert())
	before := *cursor
	if before.BackwardChar() {
		if r := before.GetChar(); r != 0 && !isSpaceRune(r) {
			text = " " + text
		}
	}
	atEnd := cursor.IsEnd()
	if !atEnd && !isSpaceRune(cursor.GetChar()) {
		text += " "
	}
	if atEnd {
		text += " "
	}
	buf.InsertAtCursor(text)
	c.FocusInput()
}

func isSpaceRune(r rune) bool {
	return strings.TrimSpace(string(r)) == "" || r == 0xa0
}

func intString(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}

// --- sending ---------------------------------------------------------------------------------

func (c *ChatPanel) doSend() {
	text := markdown.Strip(c.InputText())
	if (text == "" && len(c.chips.Paths) == 0) || c.busy {
		return
	}
	c.SetInputText("")
	attachments := c.chips.Take()
	c.walk.sent(text)
	if text == "" {
		text = app.AttachmentsOnlyText
	}
	if c.onSend != nil {
		c.onSend(text, attachments)
	}
}

func (c *ChatPanel) add(w gtk.IWidget) {
	c.list.PackStart(w, false, false, 0)
	w.ToWidget().ShowAll()
}

// --- messages ----------------------------------------------------------------------------------

func userWidgets(text string, attachments, selected []string) []gtk.IWidget {
	bubble := newLabel(text, "chat-user", true, true)
	bubble.SetHAlign(gtk.ALIGN_END)
	bubble.SetMarginStart(60)
	widgets := []gtk.IWidget{bubble}
	if len(selected) > 0 {
		note := newLabel("Selected: "+strings.Join(selected, "; "), defaultCSS, true, true)
		note.SetHAlign(gtk.ALIGN_END)
		note.SetMarginStart(60)
		note.SetXAlign(1)
		widgets = append(widgets, note)
	}
	if len(attachments) > 0 {
		names := make([]string, len(attachments))
		for i, p := range attachments {
			names[i] = baseName(p) + slash(isDir(p))
		}
		note := newLabel("Attached: "+strings.Join(names, ", "), defaultCSS, true, true)
		note.SetHAlign(gtk.ALIGN_END)
		note.SetTooltipText(strings.Join(attachments, "\n"))
		widgets = append(widgets, note)
	}
	return widgets
}

func answerLabel() *gtk.Label {
	l := newLabel("", "chat-assistant", true, true)
	l.Connect("activate-link", func(_ *gtk.Label, uri string) bool {
		OpenURL(uri)
		return true
	})
	return l
}

func noteWidget(text, iconName, css string) *gtk.Box {
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	row.PackStart(icon(iconName), false, false, 0)
	row.PackStart(newLabel(text, css, true, true), true, true, 0)
	return row
}

// SetMarkdown shows text (Markdown) in l; plain text if the markup is invalid (app.set_markdown).
func SetMarkdown(l *gtk.Label, text string) {
	markup := markdown.Markup(text)
	if gtkx.ValidMarkup(markdown.CheckableMarkup(markup)) == nil {
		l.SetMarkup(markup)
		return
	}
	l.SetText(markdown.Strip(text))
}

// AddUser shows the user's message (with notes for the attachments and the Explorer selection).
func (c *ChatPanel) AddUser(text string, attachments, selected []string) {
	c.answer = nil
	c.ClearActions()
	c.follower.Active = true
	for _, w := range userWidgets(text, attachments, selected) {
		c.add(w)
	}
}

// AddRating shows Good/Bad buttons below the current answer; callback(1 | -1 | 0) (0 = taken
// back). value is the rating shown as set. Nothing when there is no answer.
func (c *ChatPanel) AddRating(callback func(int), value int) {
	if c.answer == nil {
		return
	}
	c.render()
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	buttons := map[int]*gtk.ToggleButton{}
	busy := false
	for _, spec := range []struct {
		mine int
		icon string
		tip  string
	}{{1, "face-smile-symbolic", "Good answer"}, {-1, "face-sad-symbolic", "Bad answer"}} {
		btn, _ := gtk.ToggleButtonNew()
		btn.SetRelief(gtk.RELIEF_NONE)
		btn.SetTooltipText(spec.tip)
		btn.SetImage(icon(spec.icon))
		btn.SetActive(value == spec.mine)
		mine := spec.mine
		btn.Connect("toggled", func() {
			if busy {
				return
			}
			busy = true
			for other, w := range buttons {
				w.SetActive(other == mine && buttons[mine].GetActive())
			}
			busy = false
			if buttons[mine].GetActive() {
				callback(mine)
			} else {
				callback(0)
			}
		})
		buttons[mine] = btn
		row.PackStart(btn, false, false, 0)
	}
	row.SetHAlign(gtk.ALIGN_START)
	c.add(row)
}

// StreamText appends delta to the answer being streamed (a new answer starts after a user
// message or a note); the answer is re-rendered at most every 60 ms.
func (c *ChatPanel) StreamText(delta string) {
	if c.answer == nil {
		c.answer = answerLabel()
		c.answerText = ""
		c.add(c.answer)
	}
	c.answerText += delta
	if !c.renderPending {
		c.renderPending = true
		glib.TimeoutAdd(renderDelayMS, func() bool {
			c.render()
			return false
		})
	}
}

func (c *ChatPanel) render() {
	c.renderPending = false
	if c.answer != nil {
		SetMarkdown(c.answer, c.answerText)
	}
}

// AnswerText is the text of the answer being streamed ("" when none).
func (c *ChatPanel) AnswerText() string {
	if c.answer == nil {
		return ""
	}
	return c.answerText
}

// AddNote shows a note (a tool call, a warning, an error). actions are buttons below it; they
// work until the next message or the next note with actions (ClearActions).
func (c *ChatPanel) AddNote(text, iconName, css string, actions ...Action) {
	if iconName == "" {
		iconName = defaultIcon
	}
	if css == "" {
		css = defaultCSS
	}
	if c.answer != nil {
		c.render()
	}
	c.answer = nil
	if len(actions) == 0 {
		c.add(noteWidget(text, iconName, css))
		return
	}
	c.ClearActions()
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	row.PackStart(icon(iconName), false, false, 0)
	column := newBox(gtk.ORIENTATION_VERTICAL, 6)
	column.PackStart(newLabel(text, css, true, true), false, false, 0)
	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	for _, a := range actions {
		btn, _ := gtk.ButtonNewWithLabel(a.Label)
		cb := a.Callback
		btn.Connect("clicked", func() {
			if cb != nil {
				cb()
			}
		})
		buttons.PackStart(btn, false, false, 0)
		c.actions = append(c.actions, btn)
	}
	column.PackStart(buttons, false, false, 0)
	row.PackStart(column, true, true, 0)
	c.add(row)
}

// AddImage shows a note with a thumbnail of what view_page showed the model.
func (c *ChatPanel) AddImage(summary string, data []byte, path string) {
	c.AddNote(summary, "image-x-generic-symbolic", "")
	if thumb := ThumbnailWidget(data, path); thumb != nil {
		thumb.ToWidget().SetMarginStart(22) // under the note's text, past its icon
		c.add(thumb)
	}
}

// --- code cards (inline) -----------------------------------------------------------------------

// AddCard shows a new code card in the flow of the chat: expanded while it waits for the user,
// collapsed when it runs by itself. focus puts the keyboard on its Run button (only for the visible
// conversation: the user may be typing).
func (c *ChatPanel) AddCard(ev app.CardAdded, focus bool) {
	if c.answer != nil {
		c.render()
	}
	c.answer = nil
	var handle CardHandle
	if ev.Handle != nil {
		handle = ev.Handle
	}
	v := ev.Card
	card := newRequestCard(v, handle, v.Auto == "")
	c.cards[v.Number] = card
	card.setResult(v)
	if b := c.subagents[v.Subagent]; v.Subagent != "" && b != nil { // G14: a subagent's card sits in its block
		b.addCard(card)
	} else {
		c.add(card)
	}
	if v.Actions && focus {
		card.run.GrabFocus()
	}
}

// UpdateCard shows a card's new state, and once it ran its result below the code.
func (c *ChatPanel) UpdateCard(v app.CardView) {
	card := c.cards[v.Number]
	if card == nil {
		return
	}
	card.apply(v)
	card.setResult(v)
}

// Card is the live card with this number (tests); nil when there is none.
func (c *ChatPanel) Card(number int) *requestCard { return c.cards[number] }

// ClearActions disables the buttons of the last note: they belong to that moment.
func (c *ChatPanel) ClearActions() {
	for _, b := range c.actions {
		b.SetSensitive(false)
	}
	c.actions = nil
}

// SetBusy shows the spinner, the status text and Stop instead of Send (or the reverse).
func (c *ChatPanel) SetBusy(busy bool, status string) {
	c.busy = busy
	if busy {
		c.spinner.Start()
	} else {
		c.spinner.Stop()
	}
	c.status.SetText(status)
	c.send.SetVisible(!busy)
	c.stop.SetVisible(busy)
}

// SetStatus changes the status text only.
func (c *ChatPanel) SetStatus(status string) { c.status.SetText(status) }

// --- replay --------------------------------------------------------------------------------------

// Replay shows the end of a saved conversation (items = app.replay_items); the rest waits
// behind "Show earlier messages".
func (c *ChatPanel) Replay(items []replay.Item) {
	c.answer = nil
	c.earlier = append([]replay.Item(nil), items...)
	c.showEarlier()
	// The "Continued from the history" note is app.Conversation's Note event, not the panel's.
}

// showEarlier shows the next chunk of c.earlier above what is shown (below the button).
func (c *ChatPanel) showEarlier() {
	count := replay.Chunk(c.earlier)
	cut := len(c.earlier) - count
	chunk := c.earlier[cut:]
	c.earlier = c.earlier[:cut]
	position := 0
	if c.earlierButton != nil {
		position = 1
	}
	for _, item := range chunk {
		for _, w := range c.replayWidgets(item) {
			c.list.PackStart(w, false, false, 0)
			c.list.ReorderChild(w, position)
			w.ToWidget().ShowAll()
			position++
		}
	}
	if len(c.earlier) > 0 && c.earlierButton == nil {
		c.earlierButton, _ = gtk.ButtonNew()
		c.earlierButton.SetHAlign(gtk.ALIGN_CENTER)
		c.earlierButton.Connect("clicked", func() { c.showEarlier() })
		c.list.PackStart(c.earlierButton, false, false, 0)
		c.list.ReorderChild(c.earlierButton, 0)
		c.earlierButton.Show()
	}
	if c.earlierButton != nil {
		if len(c.earlier) > 0 {
			c.earlierButton.SetLabel("Show earlier messages (" + intString(len(c.earlier)) + " more)")
		} else {
			c.earlierButton.Destroy()
			c.earlierButton = nil
		}
	}
}

func (c *ChatPanel) replayWidgets(item replay.Item) []gtk.IWidget {
	switch item.Kind {
	case "user":
		return userWidgets(item.Text, item.Paths, item.Selected)
	case "note":
		return []gtk.IWidget{noteWidget(item.Text, orDefault(item.Icon, defaultIcon), orDefault(item.CSS, defaultCSS))}
	case "subagent":
		if item.Sub == nil {
			return nil
		}
		return []gtk.IWidget{replaySubagent(*item.Sub, item.SubCards)}
	case "card":
		if item.Card == nil {
			return nil
		}
		card := newRequestCard(*item.Card, nil, false) // read-only (no buttons), collapsed
		card.setResult(*item.Card)
		return []gtk.IWidget{card}
	}
	label := answerLabel()
	start, clipped := replay.Clip(item.Text, 0)
	if !clipped {
		SetMarkdown(label, item.Text)
		return []gtk.IWidget{label}
	}
	SetMarkdown(label, start+"\n\n…")
	btn, _ := gtk.ButtonNewWithLabel("Show the whole answer")
	btn.SetHAlign(gtk.ALIGN_START)
	btn.Connect("clicked", func() {
		SetMarkdown(label, item.Text)
		btn.Destroy()
	})
	return []gtk.IWidget{label, btn}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
