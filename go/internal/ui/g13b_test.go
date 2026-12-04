package ui

import (
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// plusLast: the "+" pseudo page is the last page and no conversation.
func plusLast(pw *panelWindow) bool {
	n := pw.tabs.GetNPages()
	return n > 1 && pw.tabs.PageNum(pw.plusPage) == n-1
}

func TestPlusPseudoTab(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	first := pw.Active()
	if pw.tabs.GetNPages() != 2 || !plusLast(pw) || len(pw.Tabs()) != 1 {
		t.Fatalf("pages %d, tabs %d", pw.tabs.GetNPages(), len(pw.Tabs()))
	}
	// A click on the "+" opens a tab before it.
	pw.PlusButton().Clicked()
	pumpUntil(t, "the second tab", func() bool { return len(pw.Tabs()) == 2 })
	second := pw.Active()
	if second == first || second == nil || pw.tabs.GetNPages() != 3 || !plusLast(pw) || pw.tabs.PageNum(second.page) != 1 {
		t.Fatalf("second selected %v, pages %d, plus last %v", second != nil && second != first, pw.tabs.GetNPages(), plusLast(pw))
	}
	// Switching to the pseudo page (keyboard, Ctrl+PgDn wrapping) never keeps it selected.
	pw.tabs.SetCurrentPage(pw.tabs.PageNum(pw.plusPage))
	pumpUntil(t, "the revert", func() bool { return !pw.PlusPageSelected() })
	if pw.Active() != second || pw.app.Current() != second.Conversation() {
		t.Error("the tab shown before is selected again")
	}
	pw.SelectTab(first)
	pw.tabs.SetCurrentPage(pw.tabs.PageNum(pw.plusPage))
	pumpUntil(t, "the revert", func() bool { return !pw.PlusPageSelected() })
	if pw.Active() != first {
		t.Error("back to the first tab")
	}
	// A tab cannot be moved past it.
	pw.tabs.ReorderChild(first.page, -1)
	pumpUntil(t, "the plus page to be last again", func() bool { return plusLast(pw) })
	if pw.tabs.GetTabReorderable(pw.plusPage) || pw.tabs.GetTabDetachable(pw.plusPage) {
		t.Error("the pseudo page is reorderable/detachable")
	}
	// Closing the last real tab (the one just before the "+") selects a real tab, not the "+".
	pw.closeTab(second)
	pumpFor(100 * time.Millisecond)
	if pw.PlusPageSelected() || pw.Active() != first || len(pw.Tabs()) != 1 || !plusLast(pw) {
		t.Errorf("after closing: plus selected %v, tabs %d", pw.PlusPageSelected(), len(pw.Tabs()))
	}
	// The pseudo page is no tab: it has no conversation.
	if pw.byPage[pw.plusPage.ToWidget().Native()] != nil {
		t.Error("plus page in byPage")
	}
	if dir := shotDir(t); dir != "" {
		pw.NewTab()
		pumpUntil(t, "a tab", func() bool { return len(pw.Tabs()) == 2 })
		pw.Active().handle(app.Title{Text: "Spectrum of the product"})
		pw.Tabs()[0].handle(app.Title{Text: "Which samples are in Main Test?"})
		pw.shot(t, "g13b-1-tab-row-with-plus")
	}
}

func TestTokenLine(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	tab := pw.Active()
	if tab.TokenLine() != "" || tab.tokens.label.GetVisible() {
		t.Fatalf("visible without usage: %q", tab.TokenLine())
	}
	known := func(in, out, cached int) app.Tokens {
		return app.Tokens{Input: in, Output: out, Cached: cached, Known: true}
	}
	tab.handle(app.UsageChanged{Last: known(3210, 402, 1024), Total: known(12300, 1100, 2048)})
	if got := tab.TokenLine(); got != "last 3.2k/402 · total 12.3k/1.1k" {
		t.Errorf("line %q", got)
	}
	if got := tab.TokenTooltip(); got != "Last request: 3,210 in (1,024 cached) / 402 out — conversation: 12,300 in (2,048 cached) / 1,100 out" {
		t.Errorf("tooltip %q", got)
	}
	// Continued conversation before its first request: only the total.
	tab.handle(app.UsageChanged{Total: known(12300, 1100, 0)})
	if got := tab.TokenLine(); got != "total 12.3k/1.1k" {
		t.Errorf("continued %q", got)
	}
	// Unknown (a CLI agent): hidden.
	tab.handle(app.UsageChanged{})
	if tab.TokenLine() != "" {
		t.Errorf("unknown shows %q", tab.TokenLine())
	}
	// Each tab has its own line.
	pw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(pw.Tabs()) == 2 })
	if pw.Active().TokenLine() != "" {
		t.Error("the new tab shows the other tab's numbers")
	}
	if shotDir(t) != "" {
		tab.handle(app.Title{Text: "Which samples are in Main Test?"})
		tab.handle(app.UserMessage{Text: "Which samples are in my collection Main Test?"})
		tab.handle(app.Text{Delta: "Three samples: API-751, API-752 and API-753."})
		tab.handle(app.UsageChanged{Last: known(3210, 402, 1024), Total: known(12300, 1100, 2048)})
		pw.SelectTab(tab)
		pw.shot(t, "g13b-2-token-line")
	}
}

// A click on the "+" tab beside its button (a press in the tab strip, then the switch to the "+" page)
// opens a tab like the button; without a press (keyboard) the switch only goes back.
func TestPlusTabPaddingClickOpensATab(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	before := len(pw.Tabs())
	pw.stripPress = time.Now()
	pw.tabs.SetCurrentPage(pw.tabs.PageNum(pw.plusPage))
	pumpUntil(t, "a new tab", func() bool { return len(pw.Tabs()) == before+1 && !pw.PlusPageSelected() })
	if !plusLast(pw) {
		t.Fatal("the + is not last")
	}
	pw.stripPress = time.Time{}
	pw.tabs.SetCurrentPage(pw.tabs.PageNum(pw.plusPage))
	pumpUntil(t, "the revert", func() bool { return !pw.PlusPageSelected() })
	pumpFor(100 * time.Millisecond)
	if len(pw.Tabs()) != before+1 {
		t.Fatalf("tabs %d, want %d", len(pw.Tabs()), before+1)
	}
}
