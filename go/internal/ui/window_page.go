package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// Fractions of the paned: the chat on the left (round 3: the dock's saved layout replaces them).
const chatFraction = 0.55

// buildConversation makes the chat, the Results panel and the header of the conversation.
func (w *Window) buildConversation(conv *app.Conversation) {
	chat, err := NewChatPanel(w.send, w.stop)
	if err != nil {
		panic(err) // GTK could not make a box: nothing works then
	}
	w.chat = chat
	if w.opts.NewResults != nil {
		w.results = w.opts.NewResults()
	} else {
		w.results = NewPlaceholderResults()
	}
	w.hdr = newHeader(conv, headerActions{
		Close:           w.Close,
		Minimize:        func() { w.win.Iconify() },
		Settings:        w.openSettings,
		NewConversation: w.newConversationRequested,
		SetAutoRun:      conv.SetAutoRun,
		SetModel:        conv.SetModel,
		ReloadModels:    conv.ReloadModels,
		CancelJob:       conv.CancelJob,
		BeginMove:       w.beginMove,
		ToggleMaximize: func() {
			if w.win.IsMaximized() {
				w.win.Unmaximize()
			} else {
				w.win.Maximize()
			}
		},
	})
	w.hdr.setRunMode(conv.AutoRun())
}

// conversationPage is the header above the chat | results paned.
func (w *Window) conversationPage() gtk.IWidget {
	main := newBox(gtk.ORIENTATION_VERTICAL, 0)
	addClass(main, "assistant-main")
	main.PackStart(w.hdr.handle, false, false, 0)

	paned, _ := gtk.PanedNew(gtk.ORIENTATION_HORIZONTAL)
	paned.SetWideHandle(true)
	paned.Pack1(w.chat, true, false)
	paned.Pack2(w.results.Widget(), true, false)
	paned.Connect("size-allocate", func() {
		// Set the divider once per paned width (set_position inside size-allocate re-runs the layout, so
		// on idle). TODO round 3: dock.Dock with the saved fractions.
		width := paned.GetAllocatedWidth()
		if width <= 1 || width == w.panedFor {
			return
		}
		w.panedFor = width
		glib.IdleAdd(func() bool {
			if !w.closed && width == w.panedFor {
				paned.SetPosition(int(float64(width) * chatFraction))
			}
			return false
		})
	})
	w.paned = paned
	main.PackStart(paned, true, true, 0)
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
