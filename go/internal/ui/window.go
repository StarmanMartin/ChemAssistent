package ui

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// GrowWaitMS is how long the window waits for the configure-event of its growth (app.py GROW_WAIT_MS).
const GrowWaitMS = 1000

// Options connect the window with the rest of the program (the binary: tray, settings, other windows).
// Every function may be nil.
type Options struct {
	// OpenSettings opens the settings window.
	OpenSettings func()
	// OnClosed runs when the window is gone (all its conversations are closed).
	OnClosed func(*Window)
	// NotifyCard raises a desktop notification for a code card that waits in a tab the user does not see
	// (a background tab, or the window without the focus; T33); its action selects the conversation.
	// nil: none.
	NotifyCard func(conversation, purpose string)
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

// Window is app.py's AssistantWindow with tabs (G10): an undecorated window that starts as a centered
// prompt and grows to the work area when the first conversation starts (prompt page -> main page). The
// main page is the header and the dock; the conversation panel of the dock is a notebook with one tab per
// conversation (Tab), so the Explorer and the Details panel are shared by all of them. Closing the window
// closes every conversation. All methods run on the GTK main thread; each conversation's events arrive
// through its own queue drained on idle.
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
	promptWalk inputWalk // Up/Down through the sent messages in the prompt entry (prompt.go)

	// main page
	tabs     *gtk.Notebook
	plusPage *gtk.Box // the "+" pseudo page (last page of tabs)
	plusBtn  *gtk.Button
	lastTab  *Tab // the tab shown before the "+" page was switched to
	// stripPress is when the primary button last went down in the tab strip: a switch to the "+" page
	// right after it was a click on the "+" tab's padding (opens a tab), else the keyboard (goes back).
	stripPress time.Time
	tabList    []*Tab
	byPage     map[uintptr]*Tab
	hdr        *header
	dock       *Dock
	explorer   *ExplorerPanel
	details    *DetailsPanel
	saver      *uilogic.SettingSaver
	dockSize   [2]int // the dock's size the pane positions were last set for
	// selection is the Explorer's selection; every tab's chip shows it (and leaves it out by itself).
	selection []SelectionItem

	layoutTimer glib.SourceHandle

	expanded bool
	closed   bool
}

// NewWindow builds the window with its prompt page (nothing is shown yet: OpenPrompt, StartEmpty,
// Resume).
func NewWindow(a *app.App, opts Options) (*Window, error) {
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return nil, err
	}
	w := &Window{app: a, opts: opts, win: win, recentIDs: map[uintptr]string{}, byPage: map[uintptr]*Tab{}}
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
	win.Connect("notify::is-active", func() { w.updateUrgency() })
	return w, nil
}

// GtkWindow is the toplevel (the binary's screenshots, tests).
func (w *Window) GtkWindow() *gtk.Window { return w.win }

// Closed reports whether the window is gone.
func (w *Window) Closed() bool { return w.closed }

// Conversation is the active tab's conversation, nil on the prompt.
func (w *Window) Conversation() *app.Conversation {
	if t := w.Active(); t != nil {
		return t.conv
	}
	return nil
}

// Chat is the active tab's ChatPanel, nil on the prompt.
func (w *Window) Chat() *ChatPanel {
	if t := w.Active(); t != nil {
		return t.chat
	}
	return nil
}

// Expanded reports whether the main page is shown.
func (w *Window) Expanded() bool { return w.expanded }

// --- showing events -------------------------------------------------------------------------------

// runAction is the click on a note's button.
func (w *Window) runAction(t *Tab, a app.Action) {
	switch a.Kind {
	case app.ActionRetry:
		t.conv.Retry()
	case app.ActionModel:
		w.OpenModelMenu()
	case app.ActionConfig:
		w.openSettings()
	case app.ActionSwitch:
		w.OpenConversation(a.Arg)
	}
}

func (w *Window) openSettings() {
	if w.opts.OpenSettings != nil {
		w.opts.OpenSettings()
		return
	}
	log.Print("settings: not available")
}

// --- starting a conversation ---------------------------------------------------------------------

// StartEmpty is Enter on an empty prompt, the tray's "New conversation" and the header's "+": a conversation
// without a first message (a settings problem stays in the prompt, or is a note in the active tab). With
// the main window open it is a new tab with the input focused.
func (w *Window) StartEmpty() { w.startConversation(app.StartOptions{Empty: true}) }

// NewTab is StartEmpty for callers that mean the tab (tray/hotkey with the window open).
func (w *Window) NewTab() { w.StartEmpty() }

// Resume continues a conversation from the history (in a new tab; an open one is selected).
func (w *Window) Resume(id string) { w.startConversation(app.StartOptions{ResumeID: id}) }

// OpenConversation is Resume for a conversation that may be open already (a job's report, the tray's
// entry): its tab is selected, else a tab is opened for it.
func (w *Window) OpenConversation(id string) {
	if t := w.tabFor(id); t != nil {
		w.SelectTab(t)
		w.presentNow()
		return
	}
	w.Resume(id)
}

// Start starts a new conversation with a first message (tests; the prompt's Enter).
func (w *Window) Start(text string, attachments []string) {
	w.startConversation(app.StartOptions{Text: text, Attachments: attachments})
}

func (w *Window) startConversation(o app.StartOptions) {
	if w.closed {
		return
	}
	if o.ResumeID != "" {
		if t := w.tabFor(o.ResumeID); t != nil {
			w.SelectTab(t)
			return
		}
	}
	t := newTab(w)
	conv, err := w.app.NewConversation(o, t.sink)
	if err != nil {
		problem := err.Error()
		var pe *app.ProblemError
		if errors.As(err, &pe) {
			problem = pe.Text
		}
		w.problem(problem)
		if o.ResumeID != "" && !w.expanded {
			w.fillRecent()
		}
		return
	}
	t.conv = conv
	if len(o.Attachments) > 0 && w.promptAtt != nil && !w.expanded {
		w.promptAtt.Take()
	}
	first := !w.expanded
	t.build()
	if first {
		w.buildMain()
		w.stack.AddNamed(w.mainPage(), "conversation")
	}
	w.addTab(t)
	if first {
		w.stack.ShowAll()
		w.dock.ShowAll() // the zones are no_show_all: they show what the layout says
		w.stack.SetVisibleChildName("conversation")
		w.expanded = true
		w.win.SetKeepAbove(false)
		w.win.SetSkipTaskbarHint(false)
		w.win.SetSkipPagerHint(false)
	}
	w.updateWindowTitle()
	switch {
	case o.ResumeID != "":
		// The history is laid out once, at the final width (a long chat took seconds per width).
		t.loading = true
		conv.Begin()
		show := func() {
			t.loading = false
			if !w.closed && !t.closed {
				conv.ShowSaved()
			}
		}
		if first {
			w.grow(show)
		} else {
			glib.IdleAdd(func() bool { show(); return false })
		}
	case o.Empty:
		conv.Begin()
		if first {
			w.grow(func() { t.chat.FocusInput() }) // once grown: the layout may move the focus meanwhile
		} else {
			glib.IdleAdd(func() bool { t.chat.FocusInput(); return false })
		}
	default:
		if first {
			w.grow(nil)
		}
		conv.Begin()
	}
}

// problem shows why no conversation could start: under the prompt, or as a note in the active tab.
func (w *Window) problem(text string) {
	if !w.expanded {
		w.showError(text)
		return
	}
	if t := w.Active(); t != nil {
		t.chat.AddNote(text, app.IconError, app.CSSError, Action{Label: "Open settings", Callback: w.openSettings})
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
	if c := w.Chat(); c != nil {
		c.FocusInput()
	}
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
func (w *Window) presentNow() { PresentWindow(w.win) }

// PresentWindow shows win in front with the focus: with the X server time as the timestamp, which the
// window manager accepts for activations without an event time (top-bar menu over D-Bus, socket);
// a plain Present() then loses to focus-stealing prevention and the window opens in the background.
func PresentWindow(win *gtk.Window) {
	win.Show()
	win.Deiconify()
	if gw, err := win.GetWindow(); err == nil {
		if ts := gtkx.ServerTime(gw); ts != 0 {
			win.PresentWithTime(ts)
			return
		}
	}
	win.Present()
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
	if t := w.Active(); t != nil && t.chat.Busy() {
		t.conv.Cancel()
		return true
	}
	return false
}

// Close closes every conversation (saved, cancelled; waiting cards rejected) and the window (T32: tabs
// are not restored).
func (w *Window) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.closePanels()
	for _, t := range w.tabList {
		t.closed = true
		t.conv.Close()
	}
	w.win.Destroy()
	if w.opts.OnClosed != nil {
		w.opts.OnClosed(w)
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
