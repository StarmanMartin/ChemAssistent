package main

import (
	"fmt"
	"strings"
	"time"

	"chemassistent-spike/ui/gtksource"
	"chemassistent-spike/ui/gtkx"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"
)

const (
	growWaitMS = 1500 // app.py GROW_WAIT_MS-like fallback
	renderMS   = 60   // streamed answers are re-rendered at most this often
)

// Window is app.py's AssistantWindow reduced to what the spike proves: one
// undecorated window, a prompt page and a conversation page. Every method runs
// on the GTK main thread.
type Window struct {
	app    *App
	w      *gtk.Window
	stack  *gtk.Stack
	entry  *gtk.Entry
	closed bool
	// expanded: the conversation page is shown and the window fills the work area
	expanded bool
	drawn    bool

	// conversation page
	list       *gtk.Box
	scroller   *gtk.ScrolledWindow
	follow     bool
	answer     *gtk.Label
	answerText string
	renderDue  bool
	streaming  bool
	stop       chan struct{}
	status     *gtk.Label
	code       *gtksource.View
	runBtn     *gtk.Button
	result     *gtk.Label
	chatInput  *gtk.Entry
}

func newWindow(app *App) *Window {
	w, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	x := &Window{app: app, w: w}
	w.SetDecorated(false)
	w.SetResizable(false)
	w.SetKeepAbove(true)
	w.SetSkipTaskbarHint(true)
	w.SetSkipPagerHint(true)
	w.SetTypeHint(gdk.WINDOW_TYPE_HINT_DIALOG)
	w.SetTitle("ChemAssistent")
	if screen := w.GetScreen(); screen != nil {
		if visual, err := screen.GetRGBAVisual(); err == nil && visual != nil && screen.IsComposited() {
			w.SetVisual(visual)
		}
	}
	x.setIcon()
	ctx, _ := w.GetStyleContext()
	ctx.AddClass("popup-window")

	x.stack, _ = gtk.StackNew()
	x.stack.SetHomogeneous(false)
	x.stack.AddNamed(x.buildPrompt(), "prompt")
	w.Add(x.stack)

	w.Connect("key-press-event", x.onKey)
	w.Connect("delete-event", func() bool { x.close(); return true })
	w.Connect("draw", func() {
		if !x.drawn {
			x.drawn = true
			app.logf("first draw (start to visible)")
		}
	})
	return x
}

func (x *Window) setIcon() {
	svg, _ := assets.ReadFile("assets/chem-assistent.svg")
	if png, err := gtkx.SVGToPNG(svg, 64); err == nil {
		if l, err := gdk.PixbufLoaderNew(); err == nil {
			l.Write(png)
			l.Close()
			if pb, err := l.GetPixbuf(); err == nil {
				x.w.SetIcon(pb)
			}
		}
	}
}

func label(text, css string, wrap bool) *gtk.Label {
	l, _ := gtk.LabelNew(text)
	l.SetXAlign(0)
	l.SetLineWrap(wrap)
	l.SetLineWrapMode(pango.WRAP_WORD_CHAR)
	if css != "" {
		ctx, _ := l.GetStyleContext()
		ctx.AddClass(css)
	}
	return l
}

// setMarkdown shows Markdown in l; plain text if Pango rejects the markup
// (app.py set_markdown()).
func setMarkdown(l *gtk.Label, text string) {
	markup := MarkdownMarkup(text)
	if gtkx.ValidMarkup(labelMarkupForCheck(markup)) == nil {
		l.SetMarkup(markup)
	} else {
		l.SetText(text)
	}
}

func (x *Window) buildPrompt() gtk.IWidget {
	box, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 8)
	ctx, _ := box.GetStyleContext()
	ctx.AddClass("prompt-box")
	box.SetBorderWidth(4)
	box.SetSizeRequest(640, -1)

	head, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 10)
	svg, _ := assets.ReadFile("assets/chem-assistent-panel.svg")
	if png, err := gtkx.SVGToPNG(svg, 28); err == nil {
		if l, err := gdk.PixbufLoaderNew(); err == nil {
			l.Write(png)
			l.Close()
			if pb, err := l.GetPixbuf(); err == nil {
				if img, err := gtk.ImageNewFromPixbuf(pb); err == nil {
					head.PackStart(img, false, false, 0)
				}
			}
		}
	}
	head.PackStart(label("Ask Chemotion", "prompt-title", false), false, false, 0)
	box.PackStart(head, false, false, 0)

	x.entry, _ = gtk.EntryNew()
	x.entry.SetPlaceholderText("What do you want to do in the ELN?")
	ectx, _ := x.entry.GetStyleContext()
	ectx.AddClass("prompt-entry")
	x.entry.Connect("activate", x.submit)
	box.PackStart(x.entry, false, false, 0)
	box.PackStart(label("Enter starts the conversation · Escape closes", "hint", false), false, false, 0)
	return box
}

func (x *Window) onKey(_ *gtk.Window, ev *gdk.Event) bool {
	if gdk.EventKeyNewFromEvent(ev).KeyVal() != gdk.KEY_Escape {
		return false
	}
	switch {
	case !x.expanded:
		x.close()
	case x.streaming:
		x.stopStream()
	default:
		return false
	}
	return true
}

func (x *Window) close() {
	if x.closed {
		return
	}
	x.stopStream()
	x.closed = true
	x.w.Destroy()
	x.app.windowClosed()
}

// present shows the window centered on the work area (prompt) and gives it the
// focus with a timestamp the window manager accepts: tray menu activations come
// over D-Bus without an event time (app.py server_time()).
func (x *Window) present() {
	x.w.ShowAll()
	if !x.expanded {
		x.center()
	}
	defer func() { x.app.logf("presented: %s", x.sizeString()) }()
	gw, _ := x.w.GetWindow()
	if ts := gtkx.ServerTime(gw); ts != 0 {
		x.w.PresentWithTime(ts)
	} else {
		x.w.Present()
	}
	x.entry.GrabFocus()
}

func workArea() gdk.Rectangle {
	display, _ := gdk.DisplayGetDefault()
	mon, err := display.GetPrimaryMonitor()
	if err != nil || mon == nil {
		mon, _ = display.GetMonitor(0)
	}
	return *mon.GetWorkarea() // excludes the GNOME top bar
}

func (x *Window) onWayland() bool { return isWayland(gtkx.DisplayType()) }

func (x *Window) center() {
	if x.onWayland() {
		x.w.SetPosition(gtk.WIN_POS_CENTER)
		return
	}
	a := workArea()
	_, w := x.w.GetPreferredWidth() // natural size; valid once the children are shown
	_, h := x.w.GetPreferredHeight()
	x.w.Move(a.GetX()+(a.GetWidth()-w)/2, a.GetY()+(a.GetHeight()-h)/3)
}

// typeAndSubmit is the demo driver for -type.
func (x *Window) typeAndSubmit(text string) {
	x.entry.SetText(text)
	x.submit()
}

// submit starts the conversation: build the page, grow, stream the fake answer.
func (x *Window) submit() {
	text := strings.TrimSpace(func() string { t, _ := x.entry.GetText(); return t }())
	if text == "" || x.expanded {
		return
	}
	x.expanded = true
	x.stack.AddNamed(x.buildConversation(), "conversation")
	x.stack.ShowAll()
	x.stack.SetVisibleChildName("conversation")
	x.w.SetKeepAbove(false)
	x.w.SetSkipTaskbarHint(false)
	x.w.SetSkipPagerHint(false)
	x.addMessage(text, true)
	x.grow(func() {
		x.app.logf("grown, size now %s", x.sizeString())
		x.startStream()
	})
}

func (x *Window) sizeString() string {
	w, h := x.w.GetSize()
	gw, _ := x.w.GetWindow()
	ox, oy := gw.GetOrigin()
	return fmt.Sprintf("%dx%d at %d,%d, maximized=%v skip-taskbar-hint=%v active=%v", w, h, ox, oy,
		x.w.IsMaximized(), x.w.GetSkipTaskbarHint(), x.w.IsActive())
}

// grow fills the work area at once and maximizes; on Wayland (no client
// positioning) it only maximizes. then runs once a configure-event reports the
// new size, or after growWaitMS.
func (x *Window) grow(then func()) {
	a := workArea()
	t0 := time.Now()
	x.w.SetResizable(true)
	if !x.onWayland() {
		x.w.Move(a.GetX(), a.GetY())
		x.w.Resize(a.GetWidth(), a.GetHeight())
	}
	x.w.Maximize()
	x.w.SetSizeRequest(-1, -1)
	x.w.Present()
	x.entryInput().GrabFocus()
	var handler glib.SignalHandle
	finished := false
	finish := func(why string) {
		if finished || x.closed {
			return
		}
		finished = true
		if handler != 0 {
			x.w.HandlerDisconnect(handler)
		}
		x.app.logf("grow: %s after %v", why, time.Since(t0).Round(time.Millisecond))
		then()
	}
	handler = x.w.Connect("configure-event", func(_ *gtk.Window, ev *gdk.Event) bool {
		c := gdk.EventConfigureNewFromEvent(ev)
		if c.Width() >= a.GetWidth()*9/10 && c.Height() >= a.GetHeight()*9/10 {
			// let GTK finish this configure before the page is laid out for the new size
			glib.IdleAdd(func() { finish("configure-event") })
		}
		return false
	})
	glib.TimeoutAdd(growWaitMS, func() bool { finish("timeout"); return false })
}

func (x *Window) entryInput() *gtk.Entry { return x.chatInput }

// --- conversation page ------------------------------------------------------
func (x *Window) buildConversation() gtk.IWidget {
	outer, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)

	header, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	header.SetBorderWidth(8)
	title := label("ChemAssistent", "card-title", false)
	header.PackStart(title, true, true, 0)
	x.status = label("", "status", false)
	header.PackEnd(x.status, false, false, 0)
	outer.PackStart(header, false, false, 0)

	paned, _ := gtk.PanedNew(gtk.ORIENTATION_HORIZONTAL)
	paned.Pack1(x.buildChat(), true, false)
	paned.Pack2(x.buildResults(), false, false)
	paned.SetWideHandle(true)
	a := workArea()
	paned.SetPosition(a.GetWidth() * 6 / 10)
	outer.PackStart(paned, true, true, 0)
	return outer
}

func (x *Window) buildChat() gtk.IWidget {
	box, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	x.scroller, _ = gtk.ScrolledWindowNew(nil, nil)
	x.scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	x.list, _ = gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 10)
	x.list.SetBorderWidth(14)
	x.scroller.Add(x.list)
	// keep the newest message in view while the user has not scrolled up
	x.follow = true
	adj := x.scroller.GetVAdjustment()
	adj.Connect("changed", func() {
		if x.follow {
			adj.SetValue(adj.GetUpper() - adj.GetPageSize())
		}
	})
	adj.Connect("value-changed", func() {
		x.follow = adj.GetValue() >= adj.GetUpper()-adj.GetPageSize()-8
	})
	box.PackStart(x.scroller, true, true, 0)

	row, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	row.SetBorderWidth(8)
	x.chatInput, _ = gtk.EntryNew()
	x.chatInput.SetPlaceholderText("Message ChemAssistent…")
	ctx, _ := x.chatInput.GetStyleContext()
	ctx.AddClass("chat-input")
	row.PackStart(x.chatInput, true, true, 0)
	send, _ := gtk.ButtonNewWithLabel("Send")
	row.PackStart(send, false, false, 0)
	box.PackStart(row, false, false, 0)
	return box
}

func (x *Window) addMessage(text string, user bool) *gtk.Label {
	css := "bubble-assistant"
	if user {
		css = "bubble-user"
	}
	l := label("", css, true)
	l.SetSelectable(true)
	l.SetXAlign(0)
	if user {
		l.SetText(text)
	} else {
		setMarkdown(l, text)
	}
	l.Connect("activate-link", func(_ *gtk.Label, uri string) bool {
		x.app.logf("link clicked: %s", uri)
		return false // default handler opens the browser
	})
	x.list.PackStart(l, false, false, 0)
	l.Show()
	return l
}

func (x *Window) buildResults() gtk.IWidget {
	box, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	box.SetSizeRequest(380, -1)
	box.PackStart(label("RESULTS", "panel-title", false), false, false, 0)

	card, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 8)
	cctx, _ := card.GetStyleContext()
	cctx.AddClass("card")
	card.SetBorderWidth(8)
	card.PackStart(label("execute_python – list the collections", "card-title", true), false, false, 0)

	buf := gtksource.NewBuffer()
	buf.SetLanguage("python")
	buf.SetStyleScheme("oblivion")
	x.code = gtksource.NewView(buf)
	x.code.SetMonospace(true)
	x.code.SetEditable(false)
	vctx, _ := x.code.GetStyleContext()
	vctx.AddClass("code-view")
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
	scroll.Add(x.code)
	card.PackStart(scroll, true, true, 0)

	buttons, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	x.runBtn, _ = gtk.ButtonNewWithLabel("Run")
	x.runBtn.SetSensitive(false)
	x.runBtn.Connect("clicked", x.run)
	reject, _ := gtk.ButtonNewWithLabel("Reject")
	reject.Connect("clicked", func() { x.runBtn.SetSensitive(false); x.result.SetText("Rejected.") })
	buttons.PackStart(x.runBtn, false, false, 0)
	buttons.PackStart(reject, false, false, 0)
	card.PackStart(buttons, false, false, 0)
	x.result = label("The code appears here when the answer contains it.", "status", true)
	card.PackStart(x.result, false, false, 0)
	box.PackStart(card, true, true, 0)
	return box
}

// run is the Run button: the code "runs" in a goroutine and the outcome comes
// back over glib.IdleAdd.
func (x *Window) run() {
	x.runBtn.SetSensitive(false)
	x.result.SetText("Running…")
	code := x.code.Buffer().Text()
	go func() {
		time.Sleep(300 * time.Millisecond) // stands in for the kernel
		n := strings.Count(code, "\n") + 1
		glib.IdleAdd(func() {
			if x.closed {
				return
			}
			x.result.SetText(fmt.Sprintf("Ran %d lines: 2 collections (fake outcome).", n))
			x.addMessage(fmt.Sprintf("**Result** of the run: %d lines executed.", n), false)
		})
	}()
}

// --- streaming --------------------------------------------------------------
// startStream runs the fake model in a goroutine; every token is handed to the
// main thread with glib.IdleAdd (the only place GTK objects are touched).
func (x *Window) startStream() {
	x.streaming = true
	x.answerText = ""
	x.answer = x.addMessage("…", false)
	x.status.SetText("thinking…")
	x.stop = make(chan struct{})
	streamFake(func(tok string) {
		glib.IdleAdd(func() {
			if x.closed || !x.streaming {
				return
			}
			x.answerText += tok
			x.scheduleRender()
		})
	}, func() {
		glib.IdleAdd(func() { x.streamDone() })
	}, x.stop)
}

func (x *Window) stopStream() {
	if x.streaming && x.stop != nil {
		select {
		case <-x.stop:
		default:
			close(x.stop)
		}
	}
}

// scheduleRender re-renders the streamed answer at most every renderMS.
func (x *Window) scheduleRender() {
	if x.renderDue {
		return
	}
	x.renderDue = true
	glib.TimeoutAdd(renderMS, func() bool {
		x.renderDue = false
		if !x.closed && x.answer != nil {
			setMarkdown(x.answer, x.answerText)
		}
		return false
	})
}

func (x *Window) streamDone() {
	if x.closed {
		return
	}
	x.streaming = false
	setMarkdown(x.answer, x.answerText)
	x.status.SetText("")
	if code, ok := ExtractCode(x.answerText); ok {
		x.code.Buffer().SetText(code)
		x.result.SetText("Waiting for your confirmation.")
		x.runBtn.SetSensitive(true)
		x.app.logf("code card filled (%d bytes)", len(code))
	}
}
