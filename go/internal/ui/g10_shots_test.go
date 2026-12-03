package ui

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
)

// The G10 screenshots (CHEMASSISTENT_SHOT_DIR=<dir>; the conversation's events are injected, no agent):
// two tabs with a waiting card inline, an inline result with a figure, a replayed conversation with cards.
func TestG10Screenshots(t *testing.T) {
	if shotDir(t) == "" {
		t.Skip("set CHEMASSISTENT_SHOT_DIR to write the screenshots")
	}
	// the conversations take the center (room for the figure), Details sits at the bottom
	layout := map[string]any{"zones": map[string]any{"left": []any{"explorer"}, "center": []any{"conversation"},
		"bottom": []any{"details"}}, "sizes": map[string]any{"left": 0.2, "bottom": 0.18}}
	pw := newPanelWindow(t, layout)
	pw.startEmpty(t)
	first := pw.Active()
	first.handle(app.Title{Text: "Which samples are in Main Test?"})
	first.handle(app.UserMessage{Text: "Which samples are in my collection Main Test?"})
	first.handle(app.Text{Delta: "I will list them with a read-only query first."})
	code := "collection = instance.get_collection_by_path('Main Test')\nresult = [{'name': s.name, 'short_label': s.short_label, 'url': s.url()} for s in collection.samples]\n"
	waiting := waitingView(1, "List the samples of Main Test", code)
	first.handle(app.CardAdded{Card: waiting, Present: true})
	pumpFor(300 * time.Millisecond)

	pw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(pw.Tabs()) == 2 })
	second := pw.Active()
	pumpFor(300 * time.Millisecond) // the new conversation's own first events come first
	second.handle(app.Title{Text: "Spectrum of the product"})
	second.handle(app.UserMessage{Text: "Plot the IR spectrum of API-751 and note the carbonyl band."})
	second.handle(app.Text{Delta: "Here is the plot; the carbonyl band sits near 1715 cm⁻¹."})
	done := waitingView(1, "Plot the IR spectrum of API-751", "import matplotlib.pyplot as plt\nplt.plot(x, y)\nplt.show()\n")
	done.State, done.Status, done.Actions, done.Editable = app.StateDone, "Ran in 2.1 s.", false, false
	done.Tag = "JupyterLab"
	done.Result = &app.CardResult{OK: true, Stdout: "carbonyl band: 1715 cm-1\n", Images: []string{testFigure(t)},
		ExchangedFiles: []string{"/tmp/exchange/ir_api751.csv"}, NotebookURL: "http://jupyter.test/lab/tree/analysis.ipynb"}
	second.handle(app.CardAdded{Card: done})
	auto := waitingView(2, "Read the sample's analyses", "result = [a.name for a in sample.analyses]")
	auto.Auto, auto.AutoBadge, auto.Editable, auto.Actions = app.AutoReadOnly, "auto · read-only", false, false
	auto.State, auto.Status = app.StateDone, "Ran in 0.4 s."
	auto.Result = &app.CardResult{OK: true, Result: json.RawMessage(`[{"name": "IR", "url": "http://eln.test/a/1"}]`)}
	second.handle(app.CardAdded{Card: auto})
	second.handle(app.LinkAdded{Link: app.Link{Section: "JupyterLab", Text: "Notebook of this conversation", URL: "http://jupyter.test/lab/tree/analysis.ipynb", Source: "#1"}})
	second.handle(app.LinkAdded{Link: app.Link{Section: "Chemotion", Text: "API-751 · product", URL: "http://eln.test/s/751", Source: "#2"}})
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "g10-2-inline-result-figure")

	pw.SelectTab(first)
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "g10-1-two-tabs-waiting-card")

	// a replayed conversation (cards from the notebook, read-only, collapsed)
	pw.NewTab()
	pumpUntil(t, "the third tab", func() bool { return len(pw.Tabs()) == 3 })
	third := pw.Active()
	pumpFor(300 * time.Millisecond)
	third.handle(app.Title{Text: "Yield of the last three runs"})
	rejected := waitingView(2, "Delete the old samples", "for s in old: s.delete()")
	rejected.State, rejected.Status, rejected.Actions, rejected.Editable = "rejected", "Rejected: not now. The code did not run.", false, false
	ran := waitingView(1, "List the last three reactions", "result = [r.short_label for r in reactions[:3]]")
	ran.State, ran.Status, ran.Actions, ran.Editable = app.StateDone, "Ran in 0.9 s.", false, false
	ran.Result = &app.CardResult{OK: true, Stdout: "3 reactions\n", Result: json.RawMessage(`[{"short_label": "API-R51", "url": "http://eln.test/r/51"}, {"short_label": "API-R52", "url": "http://eln.test/r/52"}]`)}
	ran2 := waitingView(3, "Compute the yields", "result = {'API-R51': 0.82}")
	ran2.State, ran2.Status, ran2.Actions, ran2.Editable = app.StateFailed, "Failed after 0.2 s.", false, false
	ran2.Result = &app.CardResult{OK: false, Error: "KeyError: 'API-R52'\n"}
	done1 := false
	third.chat.Replay([]replay.Item{
		{Kind: "user", Text: "What were the yields of the last three runs?"},
		{Kind: "card", Card: &ran},
		{Kind: "card", Card: &rejected},
		{Kind: "card", Card: &ran2},
		{Kind: "assistant", Text: "The first reaction gave **82 %**; the third failed on a missing key."},
	})
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "g10-4-replayed-collapsed")
	// the first replayed card opened: its code and output come back
	walk(third.chat, func(w gtk.IWidget) {
		if e, ok := w.(*gtk.Expander); ok && !done1 {
			done1 = true
			e.SetExpanded(true)
		}
	})
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "g10-5-replayed-opened")
}

// The round 2 screenshots (CHEMASSISTENT_SHOT_DIR): the hidden Conversations panel tab, the close
// confirmation of a busy tab and a conversation of the history with its cards (fakeapp).
func TestG10Round2Screenshots(t *testing.T) {
	dir := shotDir(t)
	if dir == "" {
		t.Skip("set CHEMASSISTENT_SHOT_DIR to write the screenshots")
	}
	layout := map[string]any{"zones": map[string]any{"left": []any{"explorer"}, "center": []any{"details"},
		"bottom": []any{"conversation"}}, "sizes": map[string]any{"left": 0.2, "bottom": 0.62}}
	pw := newPanelWindow(t, layout)
	if err := pw.env.SeedHistoryWithCards("ffff6666", "Yields of the last three runs", fakeapp.ReplayCards(),
		"What were the yields of the last three runs?", "The first reaction gave **82 %**; the third failed on a missing key."); err != nil {
		t.Fatal(err)
	}
	pw.startEmpty(t)
	first := pw.Active()
	pumpFor(300 * time.Millisecond)
	first.handle(app.Title{Text: "Which samples are in Main Test?"})
	first.handle(app.UserMessage{Text: "Which samples are in my collection Main Test?"})
	first.handle(app.Text{Delta: "Let me look."})
	pw.shot(t, "round2-1-panel-tab-hidden")

	pw.Resume("ffff6666")
	pumpUntil(t, "the tab", func() bool { return len(pw.Tabs()) == 2 })
	pumpUntil(t, "ShowSaved", func() bool { return !pw.Active().Loading() })
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "round2-2-replayed-with-cards")

	pw.SelectTab(first)
	first.handle(app.Busy{Busy: true, Status: "Working…"})
	first.label.close.Clicked()
	pumpFor(1500 * time.Millisecond)
	t.Logf("confirm visible %v, mapped %v", first.confirm.pop.GetVisible(), first.confirm.pop.GetMapped())
	path := filepath.Join(dir, "round2-3-close-confirmation.png")
	if screen, err := gdk.ScreenGetDefault(); err == nil {
		if root, err := screen.GetRootWindow(); err == nil {
			if err := gtkx.WindowPNG(root, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	first.confirm.keep.Clicked()
}
