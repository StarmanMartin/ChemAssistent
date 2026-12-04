package ui

import (
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
)

// The conversations' own tab row is enough: the dock's panel tab is hidden while the panel is alone in
// its zone and comes back when another panel is moved there.
func TestConversationsPanelTabIsHiddenWhileAlone(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	d := pw.Dock()
	if d.zones["bottom"].GetShowTabs() {
		t.Fatal("the Conversations tab must be hidden while it is the only panel of its zone")
	}
	if !d.zones["left"].GetShowTabs() || !d.zones["center"].GetShowTabs() {
		t.Error("other zones keep their tab")
	}
	d.Move("details", "bottom")
	pumpFor(100 * time.Millisecond)
	if !d.zones["bottom"].GetShowTabs() {
		t.Error("the tab comes back with a second panel")
	}
	d.Move("details", "center")
	pumpFor(100 * time.Millisecond)
	if d.zones["bottom"].GetShowTabs() {
		t.Error("and goes again when it is alone")
	}
}

// T33: a card that waits in a background tab is announced; one in the selected tab of a focused window is not.
func TestCardWaitingInABackgroundTabIsNotified(t *testing.T) {
	gtkTest(t)
	env, err := fakeapp.New(t.TempDir(), t.Setenv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	var mu sync.Mutex
	var notices [][2]string
	w, err := NewWindow(env.App, Options{NotifyCard: func(conv, purpose string) {
		mu.Lock()
		notices = append(notices, [2]string{conv, purpose})
		mu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.OpenPrompt()
	pumpFor(100 * time.Millisecond)
	w.StartEmpty()
	pumpUntil(t, "the first tab", func() bool { return w.Expanded() && len(w.Tabs()) == 1 })
	first := w.Active()
	w.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(w.Tabs()) == 2 })
	pumpFor(200 * time.Millisecond)
	first.handle(app.CardAdded{Card: waitingView(1, "List the samples", "result = 1")})
	mu.Lock()
	got := append([][2]string(nil), notices...)
	mu.Unlock()
	if len(got) != 1 || got[0] != [2]string{first.Conversation().ID(), "List the samples"} {
		t.Fatalf("notices %v", got)
	}
	// an auto-run card needs nobody: no notice
	auto := waitingView(2, "Read", "result = 1")
	auto.Auto, auto.Actions, auto.Editable = app.AutoReadOnly, false, false
	first.handle(app.CardAdded{Card: auto})
	mu.Lock()
	n := len(notices)
	mu.Unlock()
	if n != 1 {
		t.Errorf("an auto card was announced: %d notices", n)
	}
}

// T34: a tab that is still working asks before it closes; an idle one closes at once (TestClosingTabsAndTheWindow).
func TestClosingABusyTabAsksFirst(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	first := tw.Active()
	tw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(tw.Tabs()) == 2 })
	pumpFor(200 * time.Millisecond)
	busy := tw.Active()
	busy.handle(app.Busy{Busy: true, Status: "Working…"})
	busy.label.close.Clicked()
	if busy.Closed() || busy.confirm == nil || len(tw.Tabs()) != 2 {
		t.Fatal("a busy tab must ask first")
	}
	pumpFor(150 * time.Millisecond)
	if !busy.confirm.pop.GetVisible() {
		t.Error("the question is not shown")
	}
	busy.confirm.keep.Clicked() // keep it open
	pumpFor(100 * time.Millisecond)
	if busy.Closed() || len(tw.Tabs()) != 2 {
		t.Fatal("'Keep open' keeps it")
	}
	busy.label.close.Clicked() // again: the same question
	busy.confirm.stop.Clicked()
	pumpUntil(t, "the tab to close", func() bool { return busy.Closed() })
	if len(tw.Tabs()) != 1 || tw.Active() != first || !busy.Conversation().IsClosed() {
		t.Errorf("tabs %d, first active %v", len(tw.Tabs()), tw.Active() == first)
	}
}

// A saved conversation with cards (fakeapp) comes back with its cards, read-only.
func TestFakeAppReplaysSavedCards(t *testing.T) {
	tw := newTestWindow(t)
	if err := tw.env.SeedHistoryWithCards("eeee5555", "Yields", fakeapp.ReplayCards(), "What were the yields?", "The first gave 82 %."); err != nil {
		t.Fatal(err)
	}
	tw.open()
	tw.Resume("eeee5555")
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	pumpUntil(t, "ShowSaved", func() bool { return !tw.Active().Loading() })
	pumpFor(300 * time.Millisecond)
	expanders := 0
	walk(tw.Chat(), func(w gtk.IWidget) {
		if _, ok := w.(*gtk.Expander); ok {
			expanders++
		}
	})
	if expanders != 3 {
		t.Fatalf("%d replayed cards, want 3", expanders)
	}
	if !hasText(tw.Chat(), "Rejected: not now. The code did not run.") {
		t.Errorf("replay: %v", labelTexts(tw.Chat()))
	}
}

// The conversations' "Move to …" menu is offered from the conversation tabs, so it works while the
// dock's own tab of the panel is hidden; the panel tab follows the panel count of the new zone.
func TestConversationsMoveMenuFromTheTabRow(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	d := pw.Dock()
	if d.ZoneOf(PanelConversation) != "bottom" || d.zones["bottom"].GetShowTabs() {
		t.Fatal("start: conversations alone at the bottom, panel tab hidden")
	}
	choose := func(label string) {
		t.Helper()
		pw.tabs.Emit("popup-menu", glib.TYPE_BOOLEAN) // the Menu key on the conversation tabs
		pumpFor(100 * time.Millisecond)
		if d.popover == nil {
			t.Fatal("no menu")
		}
		kids := widgetsOf(d.popover)
		box := &gtk.Box{Container: gtk.Container{Widget: *kids[0]}}
		for _, w := range widgetsOf(box) {
			if text, err := w.GetProperty("text"); err == nil && text == label {
				if !w.GetSensitive() {
					t.Fatalf("%q is not selectable", label)
				}
				w.Emit("clicked", glib.TYPE_NONE)
				return
			}
		}
		t.Fatalf("no row %q", label)
	}
	choose("Move to Left")
	pumpUntil(t, "the move", func() bool { return d.ZoneOf(PanelConversation) == "left" })
	if !d.zones["left"].GetShowTabs() {
		t.Error("with the explorer beside it the panel tab shows")
	}
	// the current zone's own entry is greyed out
	pw.tabs.Emit("popup-menu", glib.TYPE_BOOLEAN)
	pumpFor(100 * time.Millisecond)
	kids := widgetsOf(d.popover)
	box := &gtk.Box{Container: gtk.Container{Widget: *kids[0]}}
	for _, w := range widgetsOf(box) {
		if text, err := w.GetProperty("text"); err == nil && text == "Move to Left" && w.GetSensitive() {
			t.Error("the zone the panel is in cannot be chosen")
		}
	}
	d.popover.Popdown()
	choose("Move to Bottom")
	pumpUntil(t, "the move back", func() bool { return d.ZoneOf(PanelConversation) == "bottom" })
	pumpFor(100 * time.Millisecond)
	if d.zones["bottom"].GetShowTabs() {
		t.Error("alone again: the panel tab is hidden")
	}
	if !pw.inTabStrip(5) || pw.inTabStrip(900) {
		t.Error("the tab strip is the top row only")
	}
}
