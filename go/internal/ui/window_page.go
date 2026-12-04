package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// buildMain makes what all tabs share: the header and the dock (the conversation panel is the notebook
// of tabs).
func (w *Window) buildMain() {
	w.tabs, _ = gtk.NotebookNew()
	w.tabs.SetScrollable(true)
	addClass(w.tabs, "conversation-tabs")
	plus := iconButton("list-add-symbolic", "New conversation (a new tab)", w.NewTab)
	plus.Show()
	w.tabs.SetActionWidget(plus, gtk.PACK_END)
	w.tabs.Connect("switch-page", func(_ *gtk.Notebook, page *gtk.Widget, _ int) {
		if t := w.byPage[page.Native()]; t != nil && w.hdr != nil {
			w.tabSelected(t)
		}
	})
	// The dock's own tab of this panel is hidden while it is alone in its zone: its "Move to …" menu is
	// offered from the conversation tabs (a right click on a tab or the empty strip, the Menu key).
	w.tabs.AddEvents(int(gdk.BUTTON_PRESS_MASK))
	w.tabs.Connect("button-press-event", func(nb *gtk.Notebook, ev *gdk.Event) bool {
		b := gdk.EventButtonNewFromEvent(ev)
		if b.Button() != 3 || !w.inTabStrip(b.Y()) || w.dock == nil {
			return false
		}
		w.dock.OpenMenuAt(PanelConversation, w.tabs)
		return true
	})
	w.tabs.Connect("popup-menu", func() bool {
		if w.dock != nil {
			w.dock.OpenMenuAt(PanelConversation, w.tabs)
		}
		return true
	})
	w.hdr = newHeader(headerActions{
		Close:           w.Close,
		Minimize:        func() { w.win.Iconify() },
		Settings:        w.openSettings,
		NewConversation: w.NewTab,
		SetAutoRun:      func(mode string) { w.withConv(func(c *app.Conversation) { c.SetAutoRun(mode) }) },
		SetModel:        func(model string) { w.withConv(func(c *app.Conversation) { c.SetModel(model) }) },
		ReloadModels:    func() { w.withConv(func(c *app.Conversation) { c.ReloadModels() }) },
		CancelJob:       func(id string) { w.withConv(func(c *app.Conversation) { c.CancelJob(id) }) },
		BeginMove:       w.beginMove,
		ToggleMaximize: func() {
			if w.win.IsMaximized() {
				w.win.Unmaximize()
			} else {
				w.win.Maximize()
			}
		},
		Active: w.Conversation,
		models: func(c *app.Conversation) app.ModelsView { return w.app.ModelsState(c.Model()) },
	})
	w.buildPanels()
}

func (w *Window) withConv(fn func(*app.Conversation)) {
	if c := w.Conversation(); c != nil {
		fn(c)
	}
}

// mainPage is the header above the dock.
func (w *Window) mainPage() gtk.IWidget {
	main := newBox(gtk.ORIENTATION_VERTICAL, 0)
	addClass(main, "assistant-main")
	main.PackStart(w.hdr.handle, false, false, 0)
	main.PackStart(w.dock, true, true, 0)
	return main
}

// beginMove drags the undecorated window by the header.
func (w *Window) beginMove(button uint, rootX, rootY int, ts uint32) {
	w.win.BeginMoveDrag(gdk.Button(button), rootX, rootY, ts)
}

// OpenModelMenu opens the header's model popover (the "Change model…" action).
func (w *Window) OpenModelMenu() {
	if w.hdr != nil {
		w.hdr.modelButton.SetActive(true)
	}
}

// inTabStrip says whether y (in the tabs notebook's coordinates) is in the row of the tabs.
func (w *Window) inTabStrip(y float64) bool {
	bottom := 0
	for _, t := range w.tabList {
		if a := t.label.box.GetAllocation(); a != nil && a.GetY()+a.GetHeight() > bottom {
			bottom = a.GetY() + a.GetHeight()
		}
	}
	if bottom == 0 {
		bottom = 40
	}
	return y <= float64(bottom)+6
}
