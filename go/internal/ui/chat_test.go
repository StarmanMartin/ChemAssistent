package ui

import (
	"os"
	"testing"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
)

// The widget tests need a display that is not the desktop: they run only with
// CHEMASSISTENT_GTK_TESTS=1 under xvfb-run or a broadwayd
// (GDK_BACKEND=broadway BROADWAY_DISPLAY=:7). GTK is initialised once and stays on one thread.
func TestChatPanelWidgets(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") == "" {
		t.Skip("set CHEMASSISTENT_GTK_TESTS=1 with a virtual display (xvfb-run / broadwayd)")
	}
	gtk.Init(nil)
	if err := ApplyTheme(); err != nil {
		t.Fatal(err)
	}
	var sent [][]string
	stopped := 0
	chat, err := NewChatPanel(func(text string, att []string) { sent = append(sent, append([]string{text}, att...)) }, func() { stopped++ })
	if err != nil {
		t.Fatal(err)
	}
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetDefaultSize(600, 500)
	win.Add(chat)
	win.ShowAll()
	pump := func() {
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
	}
	pump()

	// Enter sends, Shift+Enter is a newline.
	chat.SetInputText("hello")
	gtkx.PressKey(chat.input, gdk.KEY_Return, uint(gdk.SHIFT_MASK)) // the text view inserts the newline
	if len(sent) != 0 {
		t.Fatalf("sent with Shift+Enter: %v", sent)
	}
	chat.SetInputText("hello")
	if gtkx.PressKey(chat.input, gdk.KEY_Return, 0) != 1 {
		t.Error("Enter must be handled")
	}
	if len(sent) != 1 || sent[0][0] != "hello" || chat.InputText() != "" {
		t.Fatalf("sent %v, input %q", sent, chat.InputText())
	}
	// Empty input sends nothing; attachments alone send the default text.
	gtkx.PressKey(chat.input, gdk.KEY_Return, 0)
	if len(sent) != 1 {
		t.Fatalf("empty send: %v", sent)
	}
	chat.Attachments().Attach([]string{"chat_test.go", "/does/not/exist"})
	if len(chat.Attachments().Paths) != 1 {
		t.Fatalf("paths %v", chat.Attachments().Paths)
	}
	gtkx.PressKey(chat.input, gdk.KEY_Return, 0)
	if len(sent) != 2 || sent[1][0] != "Have a look at the attachments." || sent[1][1] != "chat_test.go" {
		t.Fatalf("sent %v", sent)
	}
	if len(chat.Attachments().Paths) != 0 {
		t.Error("chips not emptied")
	}
	// Busy: Send/Stop, no sending.
	chat.SetBusy(true, "Thinking…")
	chat.SetInputText("x")
	gtkx.PressKey(chat.input, gdk.KEY_Return, 0)
	if len(sent) != 2 || chat.send.GetVisible() || !chat.stop.GetVisible() {
		t.Error("busy state")
	}
	chat.SetBusy(false, "")

	// Streaming: re-rendered within ~60 ms, valid Markdown with a link becomes markup.
	chat.StreamText("**bo")
	chat.StreamText("ld** [x](https://a.b)")
	deadline := 0
	for chat.renderPending && deadline < 200 {
		glib.MainContextDefault().Iteration(false)
		deadline++
	}
	pump()
	if chat.AnswerText() != "**bold** [x](https://a.b)" {
		t.Errorf("answer text %q", chat.AnswerText())
	}
	// Notes with actions are disabled by the next message.
	called := 0
	chat.AddNote("Failed", "dialog-error-symbolic", "request-error", Action{"Retry", func() { called++ }})
	if len(chat.actions) != 1 {
		t.Fatal("no action button")
	}
	chat.actions[0].Clicked()
	if called != 1 {
		t.Error("callback not called")
	}
	btn := chat.actions[0]
	chat.AddUser("next", nil, nil)
	if btn.GetSensitive() || len(chat.actions) != 0 {
		t.Error("actions not cleared")
	}

	// Selection chip.
	chat.SetSelection([]SelectionItem{{Text: "a", Label: "A"}, {Text: "b", Label: "B"}})
	if got := chat.SelectedTexts(); len(got) != 2 || !chat.selectionChip.GetVisible() {
		t.Errorf("selection %v", got)
	}
	chat.leaveOutSelection()
	if len(chat.SelectedTexts()) != 0 || chat.selectionChip.GetVisible() {
		t.Error("selection not left out")
	}

	// Replay: chunks from the end, "Show earlier messages" adds more.
	replayed, _ := NewChatPanel(nil, nil)
	var items []replay.Item
	for i := 0; i < 150; i++ {
		items = append(items, replay.Item{Kind: "user", Text: "q"}, replay.Item{Kind: "assistant", Text: "a"})
	}
	replayed.Replay(items)
	if replayed.earlierButton == nil || len(replayed.earlier) != 300-replay.Items {
		t.Fatalf("earlier %d", len(replayed.earlier))
	}
	for replayed.earlierButton != nil {
		replayed.showEarlier()
	}
	if len(replayed.earlier) != 0 {
		t.Error("items left")
	}
}
