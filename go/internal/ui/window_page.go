package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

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
	w.buildPanels()
}

// conversationPage is the header above the dock.
func (w *Window) conversationPage() gtk.IWidget {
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
