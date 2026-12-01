package ui

import (
	"github.com/gotk3/gotk3/gtk"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

func TestWindowExplorerSelectionReachesChatAndDetails(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	ex := pw.Explorer()
	pumpUntil(t, "the tree", func() bool { return ex.find(uilogic.KindCollection, "Main Test") != nil })
	ex.expand(t, "Main Test")
	pumpUntil(t, "elements", func() bool { return ex.count(uilogic.KindElement) == 11 })
	selection, _ := ex.view.GetSelection()
	selection.SelectPath(ex.viewPath(ex.find(uilogic.KindElement, "API-751")))
	// the chat's chip and the Details panel's detail view
	pumpUntil(t, "the detail view", func() bool { return hasText(pw.Details().Content(), "Analyses") })
	texts := pw.Chat().SelectedTexts()
	if len(texts) != 1 || !strings.Contains(texts[0], `sample API-751 "Ana"`) {
		t.Fatalf("chat selection %v", texts)
	}
	// the context menu's "Mention in message" puts the reference into the chat input
	item := ex.SelectionItems()[0]
	ex.runMenu("mention", item)
	if got := strings.TrimSpace(pw.Chat().InputText()); got != item.Text {
		t.Fatalf("input %q", got)
	}
	// clearing the selection empties both
	selection.UnselectAll()
	pumpUntil(t, "the hint", func() bool { return hasText(pw.Details().Content(), uilogic.EmptyHint) })
	if len(pw.Chat().SelectedTexts()) != 0 {
		t.Fatal("the chip must go")
	}
}

// The window's ShowAll must neither bring a zone the user hid nor an empty zone back.
func TestWindowShowAllKeepsHiddenAndEmptyZonesAway(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": []any{"explorer"}, "center": []any{"details", "conversation"},
		"right": []any{"results"}, "bottom": []any{}}, "hidden": []any{"left"}}
	pw := newPanelWindow(t, saved)
	pw.startEmpty(t)
	d := pw.Dock()
	if d.zones["left"].GetVisible() || d.zones["bottom"].GetVisible() || !d.zones["center"].GetVisible() || !d.zones["right"].GetVisible() {
		t.Fatalf("visible: left %v bottom %v center %v right %v", d.zones["left"].GetVisible(), d.zones["bottom"].GetVisible(),
			d.zones["center"].GetVisible(), d.zones["right"].GetVisible())
	}
	// the panels' own content is shown
	if !hasText(pw.Details().Content(), uilogic.EmptyHint) {
		t.Fatal("the Details panel's content is missing")
	}
	pw.Window.win.ShowAll() // a second ShowAll (Python's do_show_all keeps the same promise)
	pw.Dock().ShowAll()
	if d.zones["left"].GetVisible() || d.zones["bottom"].GetVisible() {
		t.Fatal("ShowAll brought a zone back")
	}
}

func TestWindowWithoutSourceSaysChemotionIsNotSetUp(t *testing.T) {
	gtkTest(t)
	pw := newPanelWindow(t, nil)
	// a window made without a Source: build one by hand
	w, err := NewWindow(pw.env.App, Options{LayoutSaver: pw.saved.saver, LoadLayout: func() any { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.OpenPrompt()
	pumpFor(100 * time.Millisecond)
	w.StartEmpty()
	pumpUntil(t, "the page", func() bool { return w.Expanded() && w.Explorer() != nil })
	pumpUntil(t, "the problem", func() bool { return w.Explorer().problem.GetVisible() })
	if !strings.Contains(w.Explorer().problemText.GetLabel(), "Chemotion is not set up yet") {
		t.Fatalf("%q", w.Explorer().problemText.GetLabel())
	}
}

// The panel screenshots (CHEMASSISTENT_SHOT_DIR=<dir> writes them): the dock with all four zones, the
// Explorer tree with a page, Details of a sample with analyses expanded, a multi-selection of short cards
// and a rearranged dock.
func TestPanelScreenshots(t *testing.T) {
	if shotDir(t) == "" {
		t.Skip("set CHEMASSISTENT_SHOT_DIR to write the screenshots")
	}
	answer := "I found **3 samples** in `Main Test`:\n\n| Sample | Amount |\n|---|---:|\n| TST-1 | 5 mg |\n| API-751 | 7 mg |\n\nThe reaction `API-R51` uses two of them."
	pw := newPanelWindow(t, nil, fakeai.Turn{Content: answer})
	pw.OpenPrompt()
	pumpFor(100 * time.Millisecond)
	pw.Start("Which samples are in Main Test?", nil)
	pumpUntil(t, "the page", func() bool { return pw.Expanded() && pw.Dock() != nil })
	pw.idle2(t)
	ex := pw.Explorer()
	pumpUntil(t, "the tree", func() bool { return ex.find(uilogic.KindCollection, "Main Test") != nil })
	ex.expand(t, "Main Test")
	pumpUntil(t, "elements", func() bool { return ex.count(uilogic.KindElement) == 11 })
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "dock-explorer-tree")

	selection, _ := ex.view.GetSelection()
	selection.SelectPath(ex.viewPath(ex.find(uilogic.KindElement, "API-751")))
	pumpUntil(t, "the detail view", func() bool { return hasText(pw.Details().Content(), "Analyses") })
	exps := findExpanders(pw.Details().Content())
	if len(exps) == 0 {
		t.Fatal("no analyses")
	}
	exps[0].SetExpanded(true)
	pumpUntil(t, "the previews", func() bool { return pw.eln.Count("preview") > 0 })
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "dock-details-top")
	scrollToEnd(pw.Details())
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "dock-details-analyses")

	selection.UnselectAll()
	for _, label := range []string{"TST-1", "API-751", "API-R51"} {
		selection.SelectPath(ex.viewPath(ex.find(uilogic.KindElement, label)))
	}
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "dock-short-cards")

	selection.UnselectAll()
	selection.SelectPath(ex.viewPath(ex.find(uilogic.KindElement, "API-R51")))
	pumpUntil(t, "the reaction", func() bool { return hasText(pw.Details().Content(), "Starting materials") })
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "dock-details-reaction")

	pw.Dock().Move("details", "right")
	pw.Dock().SetZoneVisible("left", false)
	pumpFor(400 * time.Millisecond)
	pw.shot(t, "dock-rearranged")
}

// idle2 waits for the turn of a started conversation to end.
func (pw *panelWindow) idle2(t *testing.T) {
	t.Helper()
	pumpUntil(t, "the turn to end", func() bool {
		return pw.Chat() != nil && !pw.Chat().Busy() && pw.Conversation() != nil && !pw.Conversation().Working()
	})
	pumpFor(700 * time.Millisecond)
}

// scrollToEnd scrolls the first scrolled window below w to its end.
func scrollToEnd(w gtk.IWidget) {
	done := false
	walk(w, func(x gtk.IWidget) {
		if sw, ok := x.(*gtk.ScrolledWindow); ok && !done {
			done = true
			adj := sw.GetVAdjustment()
			adj.SetValue(adj.GetUpper() - adj.GetPageSize())
		}
	})
}

// A tab the user closes is reported (the window tells the app, which stops counting it for the pruning);
// a card the app prunes is not.
func TestResultsViewReportsTabsTheUserClosed(t *testing.T) {
	gtkTest(t)
	rv := NewResultsView()
	var closed []int
	rv.OnClosed = func(n int) { closed = append(closed, n) }
	for _, n := range []int{1, 2} {
		v := waitingView(n, "p", "x")
		v.State, v.Actions, v.Editable = app.StateDone, false, false
		rv.addCard(v, &fakeHandle{})
		rv.UpdateCard(v)
	}
	if tab := rv.cards[1]; tab == nil {
		t.Fatal("no tab")
	} else {
		tab.closeBtn.Clicked()
	}
	rv.RemoveCard(2) // the app's pruning
	if len(closed) != 1 || closed[0] != 1 {
		t.Fatalf("OnClosed got %v", closed)
	}
}

// The tab says "#n Code" for a card the model gave no purpose.
func TestResultsTabUsesTheRawPurpose(t *testing.T) {
	gtkTest(t)
	rv := NewResultsView()
	v := waitingView(1, "Run code against Chemotion", "x")
	v.RawPurpose = ""
	rv.addCard(v, &fakeHandle{})
	label, err := rv.tabs.GetTabLabel(rv.cards[1].page)
	if err != nil {
		t.Fatal(err)
	}
	if !hasText(label, "#1 Code") {
		t.Fatalf("tab label %v", labelTexts(label))
	}
}
