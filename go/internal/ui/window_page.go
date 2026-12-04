package ui

import (
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// buildMain makes what all tabs share: the header and the dock (the conversation panel is the notebook
// of tabs).
func (w *Window) buildMain() {
	w.tabs, _ = gtk.NotebookNew()
	w.tabs.SetScrollable(true)
	addClass(w.tabs, "conversation-tabs")
	w.buildPlusPage()
	w.tabs.Connect("switch-page", func(_ *gtk.Notebook, page *gtk.Widget, _ int) {
		if w.plusPage != nil && page.Native() == w.plusPage.ToWidget().Native() {
			// never stays selected: back to the real tab (a click on the "+" opens a new one)
			glib.IdleAdd(func() bool { w.leavePlus(); return false })
			return
		}
		if t := w.byPage[page.Native()]; t != nil && w.hdr != nil {
			w.tabSelected(t)
		}
	})
	// The dock's own tab of this panel is hidden while it is alone in its zone: its "Move to …" menu is
	// offered from the conversation tabs (a right click on a tab or the empty strip, the Menu key).
	w.tabs.AddEvents(int(gdk.BUTTON_PRESS_MASK))
	w.tabs.Connect("button-press-event", func(nb *gtk.Notebook, ev *gdk.Event) bool {
		b := gdk.EventButtonNewFromEvent(ev)
		if b.Button() == gdk.BUTTON_PRIMARY && w.inTabStrip(b.Y()) {
			w.stripPress = time.Now()
		}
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

// plusClickWindow is how soon after a press in the tab strip a switch to the "+" page counts as its click.
const plusClickWindow = 700 * time.Millisecond

// buildPlusPage appends the "+" pseudo page: an empty page whose tab label is the new-conversation
// button. It is no conversation (not in byPage/tabList), is never selected for long (leavePlus), stays
// the last page (new tabs are inserted before it, reordering cannot move a tab past it) and cannot be
// reordered or detached itself.
func (w *Window) buildPlusPage() {
	w.plusPage = newBox(gtk.ORIENTATION_VERTICAL, 0)
	w.plusBtn = iconButton("list-add-symbolic", "New conversation (a new tab)", w.NewTab)
	w.plusBtn.Show()
	w.plusPage.Show()
	w.tabs.AppendPage(w.plusPage, w.plusBtn)
	w.tabs.SetTabReorderable(w.plusPage, false)
	w.tabs.SetTabDetachable(w.plusPage, false)
	w.tabs.Connect("page-reordered", func() {
		glib.IdleAdd(func() bool {
			if n := w.tabs.GetNPages(); n > 1 && w.tabs.PageNum(w.plusPage) != n-1 {
				w.tabs.ReorderChild(w.plusPage, -1)
			}
			return false
		})
	})
}

// PlusPageSelected reports whether the "+" pseudo page is the current page (only briefly, between a
// switch to it and its revert).
func (w *Window) PlusPageSelected() bool {
	return w.plusPage != nil && w.tabs.GetCurrentPage() == w.tabs.PageNum(w.plusPage)
}

// PlusButton is the "+" in the tab row (tests, screenshots).
func (w *Window) PlusButton() *gtk.Button { return w.plusBtn }

// leavePlus selects a real tab again when the "+" page became the current one: the tab shown before,
// else the last one.
func (w *Window) leavePlus() {
	if w.closed || !w.PlusPageSelected() {
		return
	}
	if time.Since(w.stripPress) < plusClickWindow {
		// a click on the "+" tab beside the button: what the button does
		w.stripPress = time.Time{}
		w.NewTab()
		return
	}
	target := w.lastTab
	if target == nil || target.closed {
		target = nil
		for i := len(w.tabList) - 1; i >= 0; i-- {
			if !w.tabList[i].closed {
				target = w.tabList[i]
				break
			}
		}
	}
	if target == nil {
		return
	}
	if n := w.tabs.PageNum(target.page); n >= 0 {
		w.tabs.SetCurrentPage(n)
	}
}
