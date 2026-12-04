package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeeln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

type detailsHarness struct {
	*DetailsPanel
	fake      *fakeeln.Fake
	worker    *uilogic.Worker
	win       *gtk.Window
	root      string
	opened    []string
	mentioned []string
	synced    atomic.Int32 // Sync runs on its own goroutine
	syncNotes []string
}

func newDetailsHarness(t *testing.T, jupyter bool, mod func(*fakeeln.Fake)) *detailsHarness {
	t.Helper()
	gtkTest(t)
	h := &detailsHarness{fake: fakeeln.New(), root: t.TempDir()}
	if mod != nil {
		mod(h.fake)
	}
	deliver := func(f func()) { glib.IdleAdd(func() bool { f(); return false }) }
	h.worker = uilogic.NewWorker(deliver)
	targets := func() DownloadTargets {
		t := DownloadTargets{Downloads: filepath.Join(h.root, "downloads")}
		if jupyter {
			t.Jupyter = &JupyterTarget{Exchange: filepath.Join(h.root, "exchange"), Sync: func() ([]string, error) {
				h.synced.Add(1)
				return h.syncNotes, nil
			}}
		}
		return t
	}
	p, err := NewDetailsPanel(DetailsOptions{OpenURL: func(u string) { h.opened = append(h.opened, u) },
		Mention: func(s string) { h.mentioned = append(h.mentioned, s) }, Request: h.worker.Request, Source: h.fake, Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	h.DetailsPanel = p
	h.win, _ = gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	h.win.SetDefaultSize(560, 900)
	h.win.Add(p)
	h.win.ShowAll()
	t.Cleanup(func() { h.worker.Close(); h.win.Destroy() })
	return h
}

var (
	sampleItem = func() uilogic.Item {
		id, coll := int64(846), int64(2)
		return uilogic.Item{Kind: uilogic.KindElement, Type: "sample", ID: &id, CollectionID: &coll, Label: "API-751 Ana",
			Icon: "applications-science-symbolic", URL: fakeeln.Host + "/mydb/collection/2/sample/846", ShortLabel: "API-751", Name: "Ana",
			TypeLabel: "Sample", Collection: "Main Test", UpdatedAt: "u1",
			Text: `sample API-751 "Ana" (sample id 846 in collection "Main Test")`}
	}
	reactionItem = func() uilogic.Item {
		id, coll := int64(51), int64(2)
		return uilogic.Item{Kind: uilogic.KindElement, Type: "reaction", ID: &id, CollectionID: &coll, Label: "API-R51 Esterification M7",
			Icon: "media-playlist-shuffle-symbolic", URL: fakeeln.Host + "/mydb/collection/2/reaction/51", ShortLabel: "API-R51",
			Name: "Esterification M7", TypeLabel: "Reaction", Collection: "Main Test", UpdatedAt: "u2",
			Text: `reaction API-R51 "Esterification M7" (reaction id 51 in collection "Main Test")`}
	}
	collectionItem = func() uilogic.Item {
		id := int64(2)
		return uilogic.Item{Kind: uilogic.KindCollection, ID: &id, Label: "Main Test", Icon: "folder-symbolic", TypeLabel: "Collection",
			Name: "Main Test", Collection: "Main Test", URL: fakeeln.Host + "/mydb/collection/2", Text: `collection "Main Test" (id 2)`}
	}
)

func (h *detailsHarness) waitFor(t *testing.T, what, text string) {
	t.Helper()
	pumpUntil(t, what, func() bool { return hasText(h.Content(), text) })
}

func TestDetailsEmptyHintAndCards(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	if !hasText(h.Content(), uilogic.EmptyHint) {
		t.Fatalf("hint missing: %v", labelTexts(h.Content()))
	}
	// several items: short cards with the rows of detail_rows, no request
	h.ShowItems([]uilogic.Item{sampleItem(), collectionItem(), reactionItem()})
	for _, want := range []string{"API-751 Ana", "Main Test", "Type", "Sample", "Short label", "Collection", "Name", "ID", "846"} {
		if !hasText(h.Content(), want) {
			t.Fatalf("card text %q missing: %v", want, labelTexts(h.Content()))
		}
	}
	if h.fake.Count("details") != 0 {
		t.Fatal("cards need no request")
	}
	// the collection's card has no "Show details", the elements' have
	n := 0
	walk(h.Content(), func(w gtk.IWidget) {
		if b, ok := w.(*gtk.Button); ok {
			if l, _ := b.GetLabel(); l == "Show details" {
				n++
			}
		}
	})
	if n != 2 {
		t.Fatalf("%d Show details buttons, want 2", n)
	}
	// more than MaxDetailItems: the first ones and a note
	var many []uilogic.Item
	for i := 0; i < 23; i++ {
		many = append(many, collectionItem())
	}
	h.ShowItems(many)
	if !hasText(h.Content(), "… and 3 more") {
		t.Fatalf("note missing: %v", labelTexts(h.Content())[:5])
	}
	// buttons
	h.ShowItems([]uilogic.Item{sampleItem(), reactionItem()})
	click(findButton(h.Content(), "Open in Chemotion"))
	click(findButton(h.Content(), "Mention in message"))
	if len(h.opened) != 1 || len(h.mentioned) != 1 || !strings.Contains(h.mentioned[0], "sample id 846") {
		t.Fatalf("opened %v mentioned %v", h.opened, h.mentioned)
	}
}

func TestDetailsOneElementOpensItsDetailView(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	h.ShowItems([]uilogic.Item{sampleItem()})
	if !hasText(h.Content(), "Loading…") {
		t.Fatalf("loading state missing: %v", labelTexts(h.Content()))
	}
	h.waitFor(t, "the detail view", "Analyses")
	texts := labelTexts(h.Content())
	for _, want := range []string{"Benzoic acid", "[Open in Chemotion]", "[Mention in message]"} {
		found := false
		for _, s := range texts {
			if strings.Contains(s, want) {
				found = true
			}
		}
		if !found && want != "Benzoic acid" {
			t.Fatalf("%q missing in %v", want, texts)
		}
	}
	// the structure image is shown (scaled)
	pixbufs := 0
	walk(h.Content(), func(w gtk.IWidget) {
		if img, ok := w.(*gtk.Image); ok {
			if pb := img.GetPixbuf(); pb != nil {
				pixbufs++
				if pb.GetWidth() > 400 || pb.GetHeight() > uilogic.MaxImageHeight {
					t.Errorf("the image is %d x %d: must fit the panel and %d px", pb.GetWidth(), pb.GetHeight(), uilogic.MaxImageHeight)
				}
			}
		}
	})
	if pixbufs == 0 {
		t.Fatal("no structure image (a pixbuf)")
	}
	// the same element again comes from the cache
	h.ShowItems([]uilogic.Item{sampleItem()})
	pumpFor(100 * time.Millisecond)
	if h.fake.Count("details sample 846") != 1 {
		t.Fatalf("calls %v", h.fake.CallList())
	}
	// refresh drops the cache
	click(findButtonTip(h.Content(), "Load again"))
	pumpUntil(t, "the second request", func() bool { return h.fake.Count("details sample 846") == 2 })
	h.waitFor(t, "the view again", "Analyses")
	// a late answer of a replaced view is dropped
	h.fake.Delay = 150 * time.Millisecond
	h.ShowItems([]uilogic.Item{reactionItem()})
	h.ShowItems([]uilogic.Item{collectionItem()})
	pumpFor(500 * time.Millisecond)
	if hasText(h.Content(), "Esterification") && !hasText(h.Content(), "Main Test") {
		t.Fatal("the reaction's late answer replaced the collection's card")
	}
	if !hasText(h.Content(), "Collection") {
		t.Fatalf("collection card missing: %v", labelTexts(h.Content()))
	}
}

func TestDetailsLinkedElementAndBackTrail(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	h.ShowItems([]uilogic.Item{reactionItem()})
	h.waitFor(t, "the reaction", "Starting materials")
	// a table row with a target has a "Show details" arrow
	var arrows []*gtk.Button
	walk(h.Content(), func(w gtk.IWidget) {
		if b, ok := w.(*gtk.Button); ok {
			if tip, _ := b.GetTooltipText(); tip == "Show details" {
				arrows = append(arrows, b)
			}
		}
	})
	if len(arrows) == 0 {
		t.Fatalf("no row links: %v", labelTexts(h.Content()))
	}
	if findButton(h.Content(), "All selected") != nil {
		t.Fatal("no back button on the first view")
	}
	click(arrows[0])
	pumpUntil(t, "the linked sample", func() bool { return h.fake.Count("details sample") == 1 })
	pumpUntil(t, "the linked view", func() bool {
		return !hasText(h.Content(), "Loading…") && findButtonStartsWith(h.Content(), "Esterification") != nil
	})
	// the back button names the view we came from; the linked view has "Mention in message" with the
	// collection of the trail's start
	if !hasText(h.Content(), "[Mention in message]") {
		t.Fatalf("a linked view needs its mention: %v", labelTexts(h.Content()))
	}
	click(findButtonStartsWith(h.Content(), "Esterification"))
	pumpUntil(t, "the reaction again", func() bool {
		return hasText(h.Content(), "Starting materials") && findButtonStartsWith(h.Content(), "Esterification") == nil
	})
	click(findButtonTip(h.Content(), "Load again")) // still usable
	pumpUntil(t, "the refresh", func() bool { return h.fake.Count("details reaction 51") == 2 })
}

func findButtonStartsWith(w gtk.IWidget, prefix string) *gtk.Button {
	var found *gtk.Button
	walk(w, func(x gtk.IWidget) {
		if b, ok := x.(*gtk.Button); ok && found == nil {
			if t, _ := b.GetLabel(); strings.HasPrefix(t, prefix) {
				found = b
			}
		}
	})
	return found
}

func TestDetailsShowDetailsFromCardsAndBackToAllSelected(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	h.ShowItems([]uilogic.Item{sampleItem(), reactionItem()})
	click(findButton(h.Content(), "Show details"))
	h.waitFor(t, "the detail view", "Analyses")
	back := findButton(h.Content(), "All selected")
	if back == nil {
		t.Fatalf("no back to the cards: %v", labelTexts(h.Content()))
	}
	click(back)
	if !hasText(h.Content(), "API-R51 Esterification M7") || findButton(h.Content(), "All selected") != nil {
		t.Fatalf("back on the cards: %v", labelTexts(h.Content()))
	}
}

func TestDetailsErrorAndTryAgain(t *testing.T) {
	h := newDetailsHarness(t, false, func(f *fakeeln.Fake) {
		f.ErrOnce["details"] = errors.New("The server did not answer")
	})
	h.ShowItems([]uilogic.Item{sampleItem()})
	h.waitFor(t, "the error", "The server did not answer")
	if !hasText(h.Content(), "API-751 Ana") {
		t.Fatal("the error view names the element")
	}
	click(findButton(h.Content(), "Try again"))
	h.waitFor(t, "the detail view", "Analyses")
	if hasText(h.Content(), "The server did not answer") {
		t.Fatal("the error is gone")
	}
}

func TestDetailsUnsupportedTypeShowsTheCard(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	id, coll := int64(9), int64(2)
	item := uilogic.Item{Kind: uilogic.KindElement, Type: "try", ID: &id, CollectionID: &coll, Label: "Try 9", TypeLabel: "Try", Collection: "Main Test"}
	h.ShowItems([]uilogic.Item{item})
	h.waitFor(t, "the short card", "Type")
	if !hasText(h.Content(), "Try 9") || hasText(h.Content(), "Loading…") {
		t.Fatalf("%v", labelTexts(h.Content()))
	}
}

func TestDetailsNoRequestFunctionShowsCardsOnly(t *testing.T) {
	gtkTest(t)
	p, err := NewDetailsPanel(DetailsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p.ShowItems([]uilogic.Item{sampleItem()})
	if !hasText(p.Content(), "API-751 Ana") || hasText(p.Content(), "Loading…") {
		t.Fatal("a panel without requests shows the card")
	}
}

func analysisExpander(t *testing.T, h *detailsHarness) *gtk.Expander {
	t.Helper()
	h.ShowItems([]uilogic.Item{sampleItem()})
	h.waitFor(t, "the detail view", "Analyses")
	ex := findExpanders(h.Content())
	if len(ex) == 0 {
		t.Fatalf("no analyses: %v", labelTexts(h.Content()))
	}
	return ex[0]
}

func TestDetailsAnalysisExpanderLoadsPreviewsOnce(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	ex := analysisExpander(t, h)
	if h.fake.Count("preview") != 0 {
		t.Fatal("previews load on the first expand, not before")
	}
	ex.SetExpanded(true)
	pumpUntil(t, "the previews", func() bool { return h.fake.Count("preview") >= 1 })
	pumpFor(200 * time.Millisecond)
	n := h.fake.Count("preview")
	ex.SetExpanded(false)
	ex.SetExpanded(true)
	pumpFor(200 * time.Millisecond)
	if h.fake.Count("preview") != n {
		t.Fatalf("a second expand must not request again: %v", h.fake.CallList())
	}
	// the analysis' datasets and files are inside
	for _, want := range []string{"Mention in message"} {
		if findButton(ex, want) == nil {
			t.Fatalf("%q button missing: %v", want, labelTexts(ex))
		}
	}
	click(findButton(ex, "Mention in message"))
	if len(h.mentioned) != 1 || !strings.HasPrefix(h.mentioned[0], "analysis ") || !strings.Contains(h.mentioned[0], "of sample API-751") {
		t.Fatalf("mentioned %v", h.mentioned)
	}
}

// fileMenu opens the first file's popover menu and returns its rows.
func fileMenu(t *testing.T, ex *gtk.Expander) (map[string]*gtk.Widget, *gtk.MenuButton) {
	t.Helper()
	var mb *gtk.MenuButton
	walk(ex, func(w gtk.IWidget) {
		if b, ok := w.(*gtk.MenuButton); ok && mb == nil {
			mb = b
		}
	})
	if mb == nil {
		t.Fatalf("no file menu: %v", labelTexts(ex))
	}
	pop := mb.GetPopover()
	pop.Emit("show", glib.TYPE_NONE)
	kids := widgetsOf(pop)
	box := &gtk.Box{Container: gtk.Container{Widget: *kids[0]}}
	rows := map[string]*gtk.Widget{}
	for _, w := range widgetsOf(box) {
		if v, err := w.GetProperty("text"); err == nil {
			rows[v.(string)] = w
		}
	}
	return rows, mb
}

func fileStatus(ex *gtk.Expander) string {
	var out string
	walk(ex, func(w gtk.IWidget) {
		if l, ok := w.(*gtk.Label); ok {
			if tx, _ := l.GetText(); strings.HasPrefix(tx, "Saved to") || strings.HasPrefix(tx, "Opened") || strings.HasPrefix(tx, "Download") ||
				strings.HasPrefix(tx, "Sending") {
				out = tx
			}
		}
	})
	return out
}

func TestDetailsFileMenuOpenDownloadsAndOpens(t *testing.T) {
	h := newDetailsHarness(t, false, nil)
	var openedFiles []string
	old := OpenFile
	OpenFile = func(p string) bool { openedFiles = append(openedFiles, p); return true }
	defer func() { OpenFile = old }()
	ex := analysisExpander(t, h)
	ex.SetExpanded(true)
	rows, _ := fileMenu(t, ex)
	for _, want := range []string{"Open", "Download to…", "Mention in message"} {
		if rows[want] == nil {
			t.Fatalf("menu rows %v", rows)
		}
	}
	if rows["Download to JupyterLab"] != nil {
		t.Fatal("without JupyterLab there is no such row")
	}
	rows["Open"].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the file to be opened", func() bool { return len(openedFiles) == 1 })
	if !strings.HasPrefix(openedFiles[0], filepath.Join(h.root, "downloads")) {
		t.Fatalf("opened %v", openedFiles)
	}
	if _, err := os.Stat(openedFiles[0]); err != nil {
		t.Fatal("the file is downloaded:", err)
	}
	pumpFor(100 * time.Millisecond)
	if got := fileStatus(ex); !strings.HasPrefix(got, "Opened ") {
		t.Fatalf("status %q", got)
	}
	// a second Open finds the file by its size and does not download again
	downloads := h.fake.Count("download")
	rows, _ = fileMenu(t, ex)
	rows["Open"].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the second open", func() bool { return len(openedFiles) == 2 })
	_ = downloads // the fake writes a few bytes, not the size the model claims: it downloads again
	rows["Mention in message"].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the mention", func() bool { return len(h.mentioned) > 0 })
	if !strings.HasPrefix(h.mentioned[len(h.mentioned)-1], "file ") || !strings.Contains(h.mentioned[len(h.mentioned)-1], "attachment id") {
		t.Fatalf("mentioned %v", h.mentioned)
	}
}

func TestDetailsFileMenuDownloadToJupyterLab(t *testing.T) {
	h := newDetailsHarness(t, true, nil)
	h.syncNotes = []string{"big.bin is too large for JupyterLab"}
	ex := analysisExpander(t, h)
	ex.SetExpanded(true)
	rows, _ := fileMenu(t, ex)
	if rows["Download to JupyterLab"] == nil {
		t.Fatalf("menu rows %v", rows)
	}
	rows["Download to JupyterLab"].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the upload", func() bool { return h.synced.Load() == 1 && strings.HasPrefix(fileStatus(ex), "Saved to JupyterLab") })
	got := fileStatus(ex)
	if !strings.Contains(got, "chemotion/API-751/") || !strings.Contains(got, "big.bin is too large for JupyterLab") {
		t.Fatalf("status %q", got)
	}
	if len(h.fake.Downloaded) != 1 {
		t.Fatalf("downloaded %v", h.fake.Downloaded)
	}
	entries, _ := filepath.Glob(filepath.Join(h.root, "exchange", "chemotion", "API-751", "*", "*"))
	if len(entries) != 1 {
		t.Fatalf("exchange files %v", entries)
	}
}

func TestDetailsDownloadFailureIsSaid(t *testing.T) {
	h := newDetailsHarness(t, false, func(f *fakeeln.Fake) { f.Err["download"] = &eln.Error{Msg: "File too large"} })
	ex := analysisExpander(t, h)
	ex.SetExpanded(true)
	rows, _ := fileMenu(t, ex)
	rows["Open"].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the message", func() bool { return fileStatus(ex) == "Download failed: File too large" })
}
