package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gdk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

func promptEntryText(tw *testWindow) string { s, _ := tw.entry.GetText(); return s }

// WPG13.3: Up/Down in the prompt entry walk through the sent messages, the draft comes back, an edit
// ends the walk.
func TestPromptInputHistoryWalk(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.app.NoteSent("older question")
	tw.app.NoteSent("newer question")
	tw.SetPromptText("my draft")
	press := func(key uint) {
		t.Helper()
		if gtkx.PressKey(tw.entry, key, 0) != 1 {
			t.Fatalf("key %d not handled", key)
		}
	}
	press(gdk.KEY_Up)
	if got := promptEntryText(tw); got != "newer question" {
		t.Fatalf("first Up = %q", got)
	}
	press(gdk.KEY_Up)
	if got := promptEntryText(tw); got != "older question" {
		t.Fatalf("second Up = %q", got)
	}
	press(gdk.KEY_Up) // at the oldest: stays
	if got := promptEntryText(tw); got != "older question" {
		t.Fatalf("third Up = %q", got)
	}
	press(gdk.KEY_Down)
	press(gdk.KEY_Down)
	if got := promptEntryText(tw); got != "my draft" {
		t.Fatalf("Down past the newest = %q, want the draft", got)
	}
	if gtkx.PressKey(tw.entry, gdk.KEY_Down, 0) == 1 {
		t.Error("Down without a walk must be left to the entry")
	}
	// An edit during a walk ends it: the next Up starts again and keeps the edited text as the draft.
	press(gdk.KEY_Up)
	tw.entry.SetText("edited")
	press(gdk.KEY_Up)
	if got := promptEntryText(tw); got != "newer question" {
		t.Fatalf("Up after an edit = %q", got)
	}
	press(gdk.KEY_Down)
	if got := promptEntryText(tw); got != "edited" {
		t.Fatalf("draft after an edit = %q", got)
	}
}

// The chat input: Up only on the first line, Down only on the last, a sent message joins the history.
func TestChatInputHistoryLines(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Content: "One."}, fakeai.Turn{Content: "Two."})
	tw.open()
	tw.SetPromptText("first message")
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.idle(t)
	chat := tw.Chat()
	chat.SetInputText("second message")
	chat.doSend()
	tw.idle(t)
	pumpFor(200 * time.Millisecond)
	if chat.InputText() != "" {
		t.Fatalf("input after send = %q", chat.InputText())
	}
	chat.FocusInput()
	press := func(key uint) int { return gtkx.PressKey(chat.input, key, 0) }

	if press(gdk.KEY_Up) != 1 || chat.InputText() != "second message" {
		t.Fatalf("Up = %q", chat.InputText())
	}
	if press(gdk.KEY_Up) != 1 || chat.InputText() != "first message" {
		t.Fatalf("Up 2 = %q", chat.InputText())
	}
	if press(gdk.KEY_Down) != 1 || chat.InputText() != "second message" {
		t.Fatalf("Down = %q", chat.InputText())
	}
	if press(gdk.KEY_Down) != 1 || chat.InputText() != "" {
		t.Fatalf("Down to the draft = %q", chat.InputText())
	}

	// Several lines: the cursor in the middle line moves normally; Up on line 1 / Down on the last walk.
	chat.SetInputText("l1\nl2\nl3")
	buf, _ := chat.input.GetBuffer()
	pumpFor(100 * time.Millisecond)
	mid := buf.GetIterAtLine(1)
	buf.PlaceCursor(mid)
	pumpFor(50 * time.Millisecond)
	if press(gdk.KEY_Up) == 1 || chat.InputText() != "l1\nl2\nl3" {
		t.Fatal("Up on the middle line must be a cursor move, not a history step")
	}
	if press(gdk.KEY_Down) == 1 {
		t.Fatal("Down on the middle line must be a cursor move")
	}
	buf.PlaceCursor(buf.GetStartIter())
	pumpFor(50 * time.Millisecond)
	if press(gdk.KEY_Up) != 1 || chat.InputText() != "second message" {
		t.Fatalf("Up on the first line = %q", chat.InputText())
	}
	if press(gdk.KEY_Down) != 1 || chat.InputText() != "l1\nl2\nl3" {
		t.Fatalf("Down returns the multi-line draft: %q", chat.InputText())
	}
	// The cursor is at the end after a replacement.
	press(gdk.KEY_Up)
	if it := buf.GetIterAtMark(buf.GetInsert()); !it.IsEnd() {
		t.Error("the cursor must be at the end of the replaced text")
	}
}

// WPG13.1: the conversation notebook link shows in the Links popover after a saved turn.
func TestConversationLinkInThePopover(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Content: "Hello."})
	tw.open()
	tw.SetPromptText("hi")
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.idle(t)
	pumpUntil(t, "the conversation link", func() bool {
		return tw.Active() != nil && tw.Active().links.boxes["Conversation"].GetVisible()
	})
	box := tw.Active().links.boxes["Conversation"]
	children := box.GetChildren()
	if children.Length() != 2 { // the section label and the link row
		t.Fatalf("section children = %d", children.Length())
	}
	if !tw.hdr.linksBtn.GetVisible() {
		t.Error("the links button must show")
	}
}

// WPG13.6: a primary press on the prompt's background starts the window move; a press on the entry does not.
func TestPromptBackgroundPressMovesTheWindow(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	var moves []uint
	promptMoveHook = func(b uint) { moves = append(moves, b) }
	defer func() { promptMoveHook = nil }()
	if !tw.promptPress(1, 10, 10, 0) || len(moves) != 1 {
		t.Fatalf("primary press: moves %v", moves)
	}
	if tw.promptPress(3, 10, 10, 0) || len(moves) != 1 {
		t.Fatalf("secondary press must not move: %v", moves)
	}
}

// The notebook link next to the token line: hidden before the first save, then the local file; the
// JupyterLab copy wins once it is there; a click opens it.
func TestNotebookLinkNextToTheTokenLine(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Content: "Hello."})
	tw.open()
	tw.SetPromptText("hi")
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.idle(t)
	tab := tw.Active()
	pumpUntil(t, "the notebook link", func() bool { return tab.NotebookURL() != "" })
	if !strings.HasPrefix(tab.NotebookURL(), "file://") || !strings.HasSuffix(tab.NotebookURL(), ".ipynb") {
		t.Fatalf("local link %q", tab.NotebookURL())
	}
	jl := "http://jupyter.test/lab/tree/ChemAssistent/x/conversation.ipynb"
	tab.notebook.Offer(app.Link{Section: "Conversation", Text: app.JupyterNotebookText, URL: jl})
	tab.notebook.Offer(app.Link{Section: "Conversation", Text: app.LocalNotebookText, URL: "file:///other.ipynb"})
	tab.notebook.Offer(app.Link{Section: "Chemotion", Text: "x", URL: "http://eln/1"})
	if tab.NotebookURL() != jl {
		t.Fatalf("url %q, want the JupyterLab copy", tab.NotebookURL())
	}
	tab.tokens.Set(app.UsageChanged{Last: app.Tokens{Input: 3210, Output: 402, Known: true}, Total: app.Tokens{Input: 12300, Output: 1100, Known: true}})
	if shot := os.Getenv("CHEMASSISTENT_SHOT_DIR"); shot != "" {
		pumpFor(400 * time.Millisecond)
		_ = os.MkdirAll(shot, 0o755)
		if gw, err := tw.GtkWindow().GetWindow(); err == nil {
			if err := gtkx.WindowPNG(gw, filepath.Join(shot, "notebook-link.png")); err != nil {
				t.Error(err)
			}
		}
	}
	var opened []string
	old := OpenURL
	OpenURL = func(u string) { opened = append(opened, u) }
	defer func() { OpenURL = old }()
	tab.NotebookButton().Clicked()
	if len(opened) != 1 || opened[0] != jl {
		t.Fatalf("opened %v", opened)
	}
}
