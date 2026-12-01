package ui

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeeln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

type explorerHarness struct {
	*ExplorerPanel
	fake      *fakeeln.Fake
	win       *gtk.Window
	opened    []string
	mentioned []string
	selected  [][]uilogic.Item
	installed []string
	settings  int
}

func newExplorerHarness(t *testing.T, mod func(*fakeeln.Fake), install func(string) (bool, string)) *explorerHarness {
	t.Helper()
	gtkTest(t)
	h := &explorerHarness{fake: fakeeln.New()}
	if mod != nil {
		mod(h.fake)
	}
	p, err := NewExplorerPanel(ExplorerOptions{
		OpenURL:      func(u string) { h.opened = append(h.opened, u) },
		OpenSettings: func() { h.settings++ },
		Mention:      func(s string) { h.mentioned = append(h.mentioned, s) },
		OnSelect:     func(items []uilogic.Item) { h.selected = append(h.selected, items) },
		Source:       h.fake,
		Install:      install,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.ExplorerPanel = p
	h.win, _ = gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	h.win.SetDefaultSize(420, 640)
	h.win.Add(p)
	h.win.ShowAll() // the first map starts the load
	t.Cleanup(func() { p.Close(); h.win.Destroy() })
	return h
}

// dump lists the store depth first: "kind|text" per row, indented by depth.
func (p *ExplorerPanel) dump() []string {
	var out []string
	var walkRows func(parent *gtk.TreeIter, depth int)
	walkRows = func(parent *gtk.TreeIter, depth int) {
		var kids []*gtk.TreeIter
		if parent == nil {
			child := &gtk.TreeIter{}
			if p.store.IterChildren(nil, child) {
				for {
					c := *child
					kids = append(kids, &c)
					if !p.store.IterNext(child) {
						break
					}
				}
			}
		} else {
			kids = p.children(parent)
		}
		for _, k := range kids {
			text := p.str(&p.store.TreeModel, k, colText)
			out = append(out, strings.Repeat("  ", depth)+p.sKind(k)+"|"+text)
			walkRows(k, depth+1)
		}
	}
	walkRows(nil, 0)
	return out
}

func (p *ExplorerPanel) find(kind, contains string) *gtk.TreeIter {
	var found *gtk.TreeIter
	var visit func(parent *gtk.TreeIter)
	visit = func(parent *gtk.TreeIter) {
		var kids []*gtk.TreeIter
		if parent == nil {
			child := &gtk.TreeIter{}
			if p.store.IterChildren(nil, child) {
				for {
					c := *child
					kids = append(kids, &c)
					if !p.store.IterNext(child) {
						break
					}
				}
			}
		} else {
			kids = p.children(parent)
		}
		for _, k := range kids {
			if found == nil && p.sKind(k) == kind && strings.Contains(p.str(&p.store.TreeModel, k, colText), contains) {
				found = k
			}
			visit(k)
		}
	}
	visit(nil)
	return found
}

func (p *ExplorerPanel) count(kind string) int {
	n := 0
	for _, line := range p.dump() {
		if strings.Contains(line, kind+"|") && strings.HasPrefix(strings.TrimLeft(line, " "), kind+"|") {
			n++
		}
	}
	return n
}

func (p *ExplorerPanel) expand(t *testing.T, label string) {
	t.Helper()
	row := p.find(uilogic.KindCollection, label)
	if row == nil {
		row = p.find(uilogic.KindGroup, label)
	}
	if row == nil {
		t.Fatalf("no collection %q in %v", label, p.dump())
	}
	p.view.ExpandRow(p.viewPath(row), false)
}

func (h *explorerHarness) loaded(t *testing.T) {
	t.Helper()
	pumpUntil(t, "the collections", func() bool { return h.find(uilogic.KindCollection, "Main Test") != nil })
}

func TestExplorerLoadsTheTreeWhenMapped(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	dump := h.dump()
	want := []string{"collection|All", "collection|Main Test", "collection|Sub", "collection|Reactions", "group|Shared with me", "collection|From Ann"}
	var kinds []string
	for _, l := range dump {
		if !strings.Contains(l, "pending|") {
			kinds = append(kinds, strings.TrimLeft(l, " "))
		}
	}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("tree = %v", dump)
	}
	if h.Status() != "Open a collection to see its elements." {
		t.Fatalf("status %q", h.Status())
	}
	if h.fake.Count("types") != 1 || h.fake.Count("collections") != 1 {
		t.Fatalf("calls %v", h.fake.CallList())
	}
	// "All" has the list icon, the others folders; Shared with me its own
	if got := h.str(&h.store.TreeModel, h.find(uilogic.KindCollection, "All"), colIcon); got != "view-list-symbolic" {
		t.Fatalf("All icon %q", got)
	}
	if got := h.str(&h.store.TreeModel, h.find(uilogic.KindGroup, "Shared"), colIcon); got != "folder-publicshare-symbolic" {
		t.Fatalf("shared icon %q", got)
	}
	if h.typesLabel.GetLabel() != "Types (5 of 7)" || !h.typesButton.GetSensitive() {
		t.Fatalf("types label %q", h.typesLabel.GetLabel())
	}
}

func TestExplorerOpensACollectionAndLoadsMore(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "the first pages", func() bool {
		return h.count(uilogic.KindElement) == 11 && h.find(uilogic.KindAnchor, "More samples") != nil // 10 samples + 1 reaction
	})
	more := h.find(uilogic.KindAnchor, "More samples")
	if got := h.str(&h.store.TreeModel, more, colText); got != "<i>More samples… (10 of 12)</i>" {
		t.Fatalf("anchor %q", got)
	}
	// rows of a type come before the anchors of the next types: samples, "More samples", then the reaction
	dump := h.dump()
	var order []string
	for _, l := range dump {
		l = strings.TrimLeft(l, " ")
		if strings.HasPrefix(l, "element|") || strings.HasPrefix(l, "anchor|") {
			order = append(order, l)
		}
	}
	if !strings.HasPrefix(order[0], "element|<b>TST-1</b>  Benzoic acid test") || !strings.Contains(order[10], "More samples") ||
		!strings.Contains(order[11], "API-R51") {
		t.Fatalf("order %v", order)
	}
	// the other types had no rows: their anchors are gone, and the Sub collection is still unopened
	if h.count(uilogic.KindAnchor) != 1 {
		t.Fatalf("anchors: %v", dump)
	}
	// a click on More… loads the next page; the anchor goes when the type is complete
	h.activate(more)
	pumpUntil(t, "the second page", func() bool { return h.count(uilogic.KindElement) == 13 })
	pumpFor(100 * time.Millisecond)
	if h.count(uilogic.KindAnchor) != 0 {
		t.Fatalf("the complete type keeps its anchor: %v", h.dump())
	}
	if h.fake.Count("page 2 sample") != 2 {
		t.Fatalf("calls %v", h.fake.CallList())
	}
}

func TestExplorerEmptyCollectionAndSharedGroup(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test") // (a row below a closed one cannot open)
	h.expand(t, "Sub")
	pumpUntil(t, "Empty", func() bool { return h.find(uilogic.KindNote, "Empty") != nil })
	h.expand(t, "Shared with me")
	h.expand(t, "From Ann")
	pumpUntil(t, "the shared collection to be empty", func() bool {
		n := h.find(uilogic.KindCollection, "From Ann")
		return n != nil && len(h.children(n)) == 1 && h.sKind(h.children(n)[0]) == uilogic.KindNote
	})
}

func TestExplorerTypesPopoverLoadsAndSaves(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "elements", func() bool { return h.count(uilogic.KindElement) == 11 })
	// hide the reactions: a filter only, no request
	before := h.fake.Count("page")
	h.checks["reaction"].SetActive(false)
	if h.typesLabel.GetLabel() != "Types (4 of 7)" {
		t.Fatalf("label %q", h.typesLabel.GetLabel())
	}
	if h.fake.Count("page") != before {
		t.Fatal("hiding a type must not request anything")
	}
	// show them again: still no request (the rows are still in the store)
	h.checks["reaction"].SetActive(true)
	if h.fake.Count("page") != before {
		t.Fatal("showing a loaded type again must not request anything")
	}
	// turn a never loaded type on: loaded in the opened collection
	h.checks["wellplate"].SetActive(true)
	h.checks["wellplate"].SetActive(false)
	h.checks["screen"].SetActive(false)
	h.checks["cell_line"].SetActive(true)
	pumpUntil(t, "the cell line page", func() bool { return h.fake.Count("page 2 cell_line") == 1 })
	// closing the popover saves the choice in a goroutine
	h.typesButton.GetPopover().Emit("closed", glib.TYPE_NONE)
	pumpUntil(t, "the save", func() bool { return len(h.fake.SavedTypesList()) > 0 })
	got := h.fake.SavedTypesList()[0]
	if strings.Join(got, ",") != "sample,reaction,research_plan,cell_line" {
		t.Fatalf("saved %v", got)
	}
}

func TestExplorerSelectionDescribesAndMentions(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "elements", func() bool { return h.count(uilogic.KindElement) == 11 })
	selection, _ := h.view.GetSelection()
	// a click on an anchor or a note cannot select
	anchor := h.find(uilogic.KindAnchor, "More")
	selection.SelectPath(h.viewPath(anchor))
	if selection.CountSelectedRows() != 0 {
		t.Fatal("an anchor must not be selectable")
	}
	first := h.find(uilogic.KindElement, "TST-1")
	second := h.find(uilogic.KindElement, "API-751")
	selection.SelectPath(h.viewPath(first))
	selection.SelectPath(h.viewPath(second))
	items := h.SelectionItems()
	if len(items) != 2 {
		t.Fatalf("%d items", len(items))
	}
	it := items[0]
	if it.Label != "TST-1 Benzoic acid test" || it.Type != "sample" || it.TypeLabel != "Sample" || it.Collection != "Main Test" ||
		it.CollectionID == nil || *it.CollectionID != 2 || *it.ID != 325 || it.Icon != "applications-science-symbolic" {
		t.Fatalf("%+v", it)
	}
	if it.Text != `sample TST-1 "Benzoic acid test" (sample id 325 in collection "Main Test")` {
		t.Fatalf("text %q", it.Text)
	}
	if len(h.selected) == 0 || len(h.selected[len(h.selected)-1]) != 2 {
		t.Fatalf("OnSelect got %d calls", len(h.selected))
	}
	// a collection can be selected and described too
	selection.UnselectAll()
	selection.SelectPath(h.viewPath(h.find(uilogic.KindCollection, "Main Test")))
	items = h.SelectionItems()
	if len(items) != 1 || items[0].Kind != uilogic.KindCollection || items[0].Label != "Main Test" || items[0].TypeLabel != "Collection" {
		t.Fatalf("%+v", items)
	}
	// the context menu actions
	entries := uilogic.MenuEntries(it, true)
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	var copied string
	old := setClipboardText
	setClipboardText = func(s string) { copied = s }
	defer func() { setClipboardText = old }()
	h.runMenu("open", it)
	h.runMenu("copy", it)
	h.runMenu("mention", it)
	if len(h.opened) != 1 || !strings.HasSuffix(h.opened[0], "/sample/325") || copied != h.opened[0] || len(h.mentioned) != 1 || h.mentioned[0] != it.Text {
		t.Fatalf("opened %v copied %q mentioned %v", h.opened, copied, h.mentioned)
	}
	if h.Status() != "Link copied." {
		t.Fatalf("status %q", h.Status())
	}
	// Enter / double click on an element opens it
	h.activate(first)
	if len(h.opened) != 2 {
		t.Fatal("activating an element opens its link")
	}
}

func TestExplorerRefreshKeepsWhatWasOpen(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "the first page", func() bool { return h.find(uilogic.KindAnchor, "More samples") != nil })
	h.activate(h.find(uilogic.KindAnchor, "More samples"))
	pumpUntil(t, "all 12 samples", func() bool { return h.count(uilogic.KindElement) == 13 })
	h.expand(t, "Shared with me")
	pumpFor(100 * time.Millisecond)
	calls := h.fake.Count("page 2 sample")
	h.Refresh()
	pumpUntil(t, "everything again", func() bool {
		return h.count(uilogic.KindElement) == 13 && h.find(uilogic.KindAnchor, "More") == nil && h.find(uilogic.KindCollection, "From Ann") != nil
	})
	if h.fake.Count("page 2 sample") != calls+2 {
		t.Fatalf("a refresh must reload as many pages as were shown: %v", h.fake.CallList())
	}
	main := h.find(uilogic.KindCollection, "Main Test")
	if !h.view.RowExpanded(h.viewPath(main)) {
		t.Fatal("Main Test must be open again")
	}
	if g := h.find(uilogic.KindGroup, "Shared"); !h.view.RowExpanded(h.viewPath(g)) {
		t.Fatal("Shared with me must be open again")
	}
	if h.fake.Count("types") != 2 || h.fake.Count("collections") != 2 {
		t.Fatalf("calls %v", h.fake.CallList())
	}
}

func TestExplorerShowsAnErrorAndRetries(t *testing.T) {
	h := newExplorerHarness(t, func(f *fakeeln.Fake) {
		f.Err["types"] = &eln.Error{Msg: eln.NotConfigured}
	}, nil)
	pumpUntil(t, "the problem", func() bool { return h.problem.GetVisible() })
	if !strings.Contains(h.problemText.GetLabel(), "Chemotion is not set up yet") || !h.settingsBtn.GetVisible() || h.changeBtn.GetVisible() {
		t.Fatalf("problem %q settings %v change %v", h.problemText.GetLabel(), h.settingsBtn.GetVisible(), h.changeBtn.GetVisible())
	}
	click(h.settingsBtn)
	if h.settings != 1 {
		t.Fatal("Open settings…")
	}
	delete(h.fake.Err, "types")
	retry := findButton(h.problem, "Try again")
	click(retry)
	pumpUntil(t, "the tree", func() bool { return h.find(uilogic.KindCollection, "Main Test") != nil })
	if h.problem.GetVisible() {
		t.Fatal("the problem must be gone")
	}
}

func TestExplorerPageErrorRowRetriesWithOneClick(t *testing.T) {
	h := newExplorerHarness(t, func(f *fakeeln.Fake) {
		f.ErrOnce["page"] = errors.New("timeout")
	}, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "the error row", func() bool { return h.find(uilogic.KindAnchor, "Could not load") != nil })
	row := h.find(uilogic.KindAnchor, "Could not load")
	if got := h.str(&h.store.TreeModel, row, colTooltip); got != "timeout" {
		t.Fatalf("tooltip %q", got)
	}
	h.activate(row)
	pumpUntil(t, "the rows", func() bool { return h.count(uilogic.KindElement) > 0 })
}

func TestExplorerChangeReleaseInstallsAndReloads(t *testing.T) {
	var mu sync.Mutex
	var releases []string
	h := newExplorerHarness(t, func(f *fakeeln.Fake) {
		f.ErrOnce["types"] = &eln.Error{Msg: "ELN 3.1.2 needs chemotionapi v312.0.1", Release: "v312.0.1"}
	}, func(release string) (bool, string) {
		mu.Lock()
		releases = append(releases, release)
		mu.Unlock()
		return true, "Installed " + release
	})
	pumpUntil(t, "the problem", func() bool { return h.changeBtn.GetVisible() })
	if got, _ := h.changeBtn.GetLabel(); got != "Change to v312.0.1" {
		t.Fatalf("button %q", got)
	}
	click(h.changeBtn)
	if !strings.HasPrefix(h.Status(), "Installing chemotionapi v312.0.1") || h.changeBtn.GetSensitive() {
		t.Fatalf("status %q", h.Status())
	}
	pumpUntil(t, "the tree after the install", func() bool { return h.find(uilogic.KindCollection, "Main Test") != nil })
	mu.Lock()
	defer mu.Unlock()
	if len(releases) != 1 || releases[0] != "v312.0.1" {
		t.Fatal(releases)
	}
	if h.installing {
		t.Fatal("the install is over")
	}
}

func TestExplorerWithoutInstallHasNoChangeButton(t *testing.T) {
	h := newExplorerHarness(t, func(f *fakeeln.Fake) {
		f.Err["types"] = &eln.Error{Msg: "wrong line", Release: "v312.0.1"}
	}, nil)
	pumpUntil(t, "the problem", func() bool { return h.problem.GetVisible() })
	if h.changeBtn.GetVisible() {
		t.Fatal("no install function: no Change to button")
	}
}

func TestExplorerTypeAhead(t *testing.T) {
	h := newExplorerHarness(t, nil, nil)
	h.loaded(t)
	h.expand(t, "Main Test")
	pumpUntil(t, "elements", func() bool { return h.count(uilogic.KindElement) == 11 })
	row := h.find(uilogic.KindElement, "API-751")
	if h.searchEqual(&h.store.TreeModel, 0, "ana", row) { // false = a match
		t.Fatal("the name must match")
	}
	if !h.searchEqual(&h.store.TreeModel, 0, "zzz", row) {
		t.Fatal("no match expected")
	}
	if !h.searchEqual(&h.store.TreeModel, 0, "ana", h.find(uilogic.KindAnchor, "More")) {
		t.Fatal("anchors never match")
	}
}
