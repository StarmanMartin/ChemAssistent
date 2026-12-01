package ui

import (
	"errors"
	"log"
	"strings"
	"sync"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/markdown"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// GrowWaitMS is how long the window waits for the configure-event of its growth (app.py GROW_WAIT_MS).
const GrowWaitMS = 1000

// Options connect the window with the rest of the program (the binary: tray, settings, other windows).
// Every function may be nil.
type Options struct {
	// OpenSettings opens the settings window (TODO round 3: the Go settings; until then a log line).
	OpenSettings func()
	// NewResults makes the Results panel (the binary: NewResultsView; default: PlaceholderResults). TODO round 3: the dock holds it.
	NewResults func() ResultsSink
	// OnNewConversation runs after the header's "New conversation" closed this window: the binary shows
	// a new prompt.
	OnNewConversation func()
	// OnResume runs after this window closed to continue another conversation (a note's "Switch to it").
	OnResume func(id string)
	// OnClosed runs when the window is gone.
	OnClosed func(*Window)
	// Source is the ELN for the Explorer and the Details panel (the binary: *eln.Source; nil: "Chemotion is
	// not set up").
	Source uilogic.Source
	// Install installs the chemotionapi release the Explorer's error suggests ("Change to …"); nil: no button.
	Install func(release string) (ok bool, text string)
	// LayoutSaver saves the dock layout (default: LayoutSaver); LoadLayout reads the saved one (default: the
	// saver's latest value, else the config's dock_layout).
	LayoutSaver *uilogic.SettingSaver
	LoadLayout  func() any
}

// Window is app.py's AssistantWindow: an undecorated window that starts as a centered prompt and grows
// to the work area when a conversation starts (prompt page -> conversation page). One window holds at
// most one conversation (the header's "New conversation" closes it and opens a new window). All
// methods run on the GTK main thread; the app's events arrive through a queue drained on idle.
type Window struct {
	app  *app.App
	opts Options
	win  *gtk.Window

	stack *gtk.Stack

	// prompt page
	entry      *gtk.Entry
	hint       *gtk.Label
	errLabel   *gtk.Label
	recent     *gtk.Box
	recentList *gtk.ListBox
	recentIDs  map[uintptr]string
	recentRows []*gtk.ListBoxRow
	promptAtt  *Attachments

	// conversation page
	conv     *app.Conversation
	chat     *ChatPanel
	results  ResultsSink
	hdr      *header
	dock     *Dock
	explorer *ExplorerPanel
	details  *DetailsPanel
	saver    *uilogic.SettingSaver
	dockSize [2]int // the dock's size the pane positions were last set for

	layoutTimer glib.SourceHandle

	expanded bool
	closed   bool
	loading  bool

	queueMu   sync.Mutex
	queue     []app.Event
	scheduled bool
}

// NewWindow builds the window with its prompt page (nothing is shown yet: OpenPrompt, StartEmpty,
// Resume).
func NewWindow(a *app.App, opts Options) (*Window, error) {
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return nil, err
	}
	w := &Window{app: a, opts: opts, win: win, recentIDs: map[uintptr]string{}}
	win.SetTitle("ChemAssistent")
	win.SetDecorated(false)
	win.SetResizable(false)
	win.SetKeepAbove(true)
	win.SetSkipTaskbarHint(true)
	win.SetSkipPagerHint(true)
	win.SetTypeHint(gdk.WINDOW_TYPE_HINT_DIALOG)
	if png, err := AppIconPNG(64); err == nil {
		if pb := pixbufFromPNG(png); pb != nil {
			win.SetIcon(pb)
		}
	}
	if screen := win.GetScreen(); screen != nil {
		if visual, err := screen.GetRGBAVisual(); err == nil && visual != nil && screen.IsComposited() {
			win.SetVisual(visual)
		}
	}
	addClass(win, "popup-window")

	w.stack, _ = gtk.StackNew()
	w.stack.SetHHomogeneous(false)
	w.stack.SetVHomogeneous(false)
	w.stack.AddNamed(w.buildPrompt(), "prompt")
	win.Add(w.stack)

	win.Connect("key-press-event", func(_ *gtk.Window, ev *gdk.Event) bool {
		return w.onKey(gdk.EventKeyNewFromEvent(ev).KeyVal())
	})
	win.Connect("delete-event", func() bool { w.Close(); return true })
	return w, nil
}

// GtkWindow is the toplevel (the binary's screenshots, tests).
func (w *Window) GtkWindow() *gtk.Window { return w.win }

// Closed reports whether the window is gone.
func (w *Window) Closed() bool { return w.closed }

// Conversation is the open conversation, nil on the prompt.
func (w *Window) Conversation() *app.Conversation { return w.conv }

// Chat is the conversation's ChatPanel, nil on the prompt.
func (w *Window) Chat() *ChatPanel { return w.chat }

// Expanded reports whether the conversation page is shown.
func (w *Window) Expanded() bool { return w.expanded }

// --- events ------------------------------------------------------------------------------------

// sink is the conversation's Sink: events from any goroutine go into a queue that one idle callback
// drains on the main thread, in order.
func (w *Window) sink(e app.Event) {
	w.queueMu.Lock()
	w.queue = append(w.queue, e)
	schedule := !w.scheduled
	w.scheduled = true
	w.queueMu.Unlock()
	if schedule {
		glib.IdleAdd(func() bool {
			w.queueMu.Lock()
			batch := w.queue
			w.queue, w.scheduled = nil, false
			w.queueMu.Unlock()
			for _, e := range batch {
				if !w.closed {
					w.handle(e)
				}
			}
			return false
		})
	}
}

// handle shows one event (main thread).
func (w *Window) handle(e app.Event) {
	conv, chat := w.conv, w.chat
	if chat == nil || conv == nil {
		return
	}
	switch e := e.(type) {
	case app.Title:
		w.win.SetTitle(app.WindowTitle(e.Text))
	case app.UserMessage:
		chat.AddUser(e.Text, e.Attachments, e.Selected)
	case app.Text:
		chat.StreamText(e.Delta)
	case app.Busy:
		chat.SetBusy(e.Busy, e.Status)
	case app.Note:
		var actions []Action
		for _, a := range e.Actions {
			a := a
			actions = append(actions, Action{Label: a.Label, Callback: func() { w.runAction(a) }})
		}
		chat.AddNote(e.Text, e.Icon, e.CSS, actions...)
	case app.ClearActions:
		chat.ClearActions()
	case app.ImageNote:
		chat.AddImage(e.Summary, e.Data, e.Path)
	case app.CardAdded:
		w.results.AddCard(e)
		if e.Present && w.dock != nil {
			w.dock.Present(PanelResults) // auto-run cards do not
		}
	case app.CardChanged:
		w.results.UpdateCard(e.Card)
	case app.CardRemoved:
		w.results.RemoveCard(e.Number)
	case app.LinkAdded:
		w.results.AddLink(e)
	case app.RatingOffer:
		index := e.Index
		chat.AddRating(func(value int) { conv.Rate(index, value) }, e.Value)
	case app.TurnEnded:
		// the status line and Send/Stop follow Busy; nothing else to do
	case app.Replay:
		chat.Replay(replayItems(e.Replayer))
	case app.FocusInput:
		chat.FocusInput()
	case app.ModelsView:
		w.hdr.setModels(e)
	case app.ModelSwitched:
		w.hdr.setModelLabel(e.Label)
	case app.RunModeChanged:
		w.hdr.setRunMode(e.Mode)
	case app.JobsMenu:
		w.hdr.setJobs(e)
	case app.Closed:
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
				Icon: it.Icon, CSS: it.CSS})
		}
		all = append(items, all...)
	}
	return all
}

// runAction is the click on a note's button.
func (w *Window) runAction(a app.Action) {
	switch a.Kind {
	case app.ActionRetry:
		if w.conv != nil {
			w.conv.Retry()
		}
	case app.ActionModel:
		w.OpenModelMenu()
	case app.ActionConfig:
		w.openSettings()
	case app.ActionSwitch:
		w.switchTo(a.Arg)
	}
}

func (w *Window) openSettings() {
	if w.opts.OpenSettings != nil {
		w.opts.OpenSettings()
		return
	}
	log.Print("settings: not available in this version yet (TODO G5 round 3)")
}

// switchTo closes this conversation and continues another one (a finished job's).
func (w *Window) switchTo(id string) {
	w.Close()
	if w.opts.OnResume != nil {
		w.opts.OnResume(id)
	}
}

// --- starting a conversation ---------------------------------------------------------------------

// StartEmpty is Enter on an empty prompt and the tray's "New conversation": the conversation view
// without a first message (a settings problem stays in the prompt).
func (w *Window) StartEmpty() { w.startConversation(app.StartOptions{Empty: true}) }

// Resume continues a conversation from the history.
func (w *Window) Resume(id string) { w.startConversation(app.StartOptions{ResumeID: id}) }

// Start starts a new conversation with a first message (tests; the prompt's Enter).
func (w *Window) Start(text string, attachments []string) {
	w.startConversation(app.StartOptions{Text: text, Attachments: attachments})
}

func (w *Window) startConversation(o app.StartOptions) {
	if w.expanded || w.closed {
		return
	}
	conv, err := w.app.NewConversation(o, w.sink)
	if err != nil {
		var problem *app.ProblemError
		if errors.As(err, &problem) {
			w.showError(problem.Text)
		} else {
			w.showError(err.Error())
		}
		if o.ResumeID != "" {
			w.fillRecent()
		}
		return
	}
	if len(o.Attachments) > 0 {
		w.promptAtt.Take()
	}
	w.conv = conv
	w.buildConversation(conv)
	w.stack.AddNamed(w.conversationPage(), "conversation")
	w.stack.ShowAll()
	w.dock.ShowAll() // the zones are no_show_all: they show what the layout says
	w.stack.SetVisibleChildName("conversation")
	w.expanded = true
	w.win.SetKeepAbove(false)
	w.win.SetSkipTaskbarHint(false)
	w.win.SetSkipPagerHint(false)
	w.win.SetTitle(app.WindowTitle(conv.Title()))
	switch {
	case o.ResumeID != "":
		// The history is laid out once, at the final width (a long chat took seconds per width).
		w.loading = true
		conv.Begin()
		w.grow(func() {
			w.loading = false
			if !w.closed {
				conv.ShowSaved()
			}
		})
	case o.Empty:
		conv.Begin()
		w.grow(func() { w.chat.FocusInput() }) // once grown: the layout may move the focus meanwhile
	default:
		w.grow(nil)
		conv.Begin()
	}
}

// --- growing -------------------------------------------------------------------------------------

func workArea() gdk.Rectangle {
	display, err := gdk.DisplayGetDefault()
	if err != nil {
		return gdk.Rectangle{}
	}
	mon, err := display.GetPrimaryMonitor()
	if err != nil || mon == nil {
		mon, err = display.GetMonitor(0)
		if err != nil || mon == nil {
			return gdk.Rectangle{}
		}
	}
	return *mon.GetWorkarea() // excludes the GNOME top bar
}

func onWayland() bool { return strings.Contains(gtkx.DisplayType(), "Wayland") }

// grow fills the work area at once (an animation re-laid out the chat at every step) and maximizes;
// on Wayland, which ignores client positioning, it only maximizes. then runs once a configure-event
// reports the new size, or after GrowWaitMS.
func (w *Window) grow(then func()) {
	area := workArea()
	w.win.SetResizable(true)
	if !onWayland() && area.GetWidth() > 0 {
		w.win.Move(area.GetX(), area.GetY())
		w.win.Resize(area.GetWidth(), area.GetHeight())
	}
	w.win.Maximize()
	w.win.SetSizeRequest(-1, -1)
	w.presentNow()
	w.chat.FocusInput()
	if then == nil {
		return
	}
	var handler glib.SignalHandle
	finished := false
	finish := func() {
		if finished || w.closed {
			return
		}
		finished = true
		if handler != 0 {
			w.win.HandlerDisconnect(handler)
		}
		then()
	}
	handler = w.win.Connect("configure-event", func(_ *gtk.Window, ev *gdk.Event) bool {
		c := gdk.EventConfigureNewFromEvent(ev)
		if c.Width() >= area.GetWidth()*9/10 && c.Height() >= area.GetHeight()*9/10 {
			// let GTK finish this configure before the page is laid out for the new size
			glib.IdleAdd(func() bool { finish(); return false })
		}
		return false
	})
	glib.TimeoutAdd(GrowWaitMS, func() bool { finish(); return false })
}

// presentNow shows the window and gives it the focus with a timestamp the window manager accepts:
// menu activations from the top bar arrive over D-Bus without an event time (app.py server_time()).
func (w *Window) presentNow() {
	w.win.Show()
	w.win.Deiconify()
	if gw, err := w.win.GetWindow(); err == nil {
		if ts := gtkx.ServerTime(gw); ts != 0 {
			w.win.PresentWithTime(ts)
			return
		}
	}
	w.win.Present()
}

// --- keys and closing -----------------------------------------------------------------------------

func (w *Window) onKey(keyval uint) bool {
	if keyval != gdk.KEY_Escape {
		return false
	}
	if !w.expanded {
		w.Close()
		return true
	}
	if w.chat != nil && w.chat.Busy() && w.conv != nil {
		w.conv.Cancel()
		return true
	}
	return false
}

// Close ends the conversation (saved, cancelled; waiting cards rejected) and closes the window.
func (w *Window) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.closePanels()
	if w.conv != nil {
		w.conv.Close()
	}
	w.win.Destroy()
	if w.opts.OnClosed != nil {
		w.opts.OnClosed(w)
	}
}

// newConversationRequested is the header's "New conversation": close this one, the binary shows a
// new prompt (owner decision: back to the small prompt).
func (w *Window) newConversationRequested() {
	w.Close()
	if w.opts.OnNewConversation != nil {
		w.opts.OnNewConversation()
	}
}

// stop is the Stop button.
func (w *Window) stop() {
	if w.conv != nil {
		w.conv.Cancel()
	}
}

// send is the ChatPanel's onSend.
func (w *Window) send(text string, attachments []string) {
	if w.conv == nil {
		return
	}
	text = markdown.Strip(text)
	selected := w.chat.SelectedTexts()
	if !w.conv.Send(app.SendOptions{Text: text, Attachments: attachments, Selected: selected}) {
		// a turn runs, the history is still loading or the conversation is closed: give it back
		w.chat.SetInputText(text)
		w.chat.Attachments().Attach(attachments)
	}
}

// Screenshot writes a PNG of the window (its own GdkWindow).
func (w *Window) Screenshot(path string) error {
	gw, err := w.win.GetWindow()
	if err != nil {
		return err
	}
	return gtkx.WindowPNG(gw, path)
}
