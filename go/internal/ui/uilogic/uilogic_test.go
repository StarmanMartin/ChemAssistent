package uilogic

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

func TestSettingSaverCollapsesToTheNewest(t *testing.T) {
	var mu sync.Mutex
	var saved []any
	gate := make(chan struct{})
	s := NewSettingSaver("dock_layout", func(key string, value any) error {
		<-gate
		mu.Lock()
		saved = append(saved, value)
		mu.Unlock()
		return nil
	})
	s.Save(1)
	s.Save(2)
	s.Save(3)
	if v, ok := s.Latest(); !ok || v != 3 {
		t.Fatalf("latest = %v %v", v, ok)
	}
	close(gate)
	s.Flush(2 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(saved) == 0 || saved[len(saved)-1] != 3 || len(saved) > 2 {
		t.Fatalf("saved %v: the first may go out alone, then only the newest", saved)
	}
}

func TestSettingSaverSurvivesFailuresAndPanics(t *testing.T) {
	var calls atomic.Int32
	s := NewSettingSaver("k", func(string, any) error {
		if calls.Add(1) == 1 {
			panic("boom")
		}
		return errors.New("disk full")
	})
	s.Save("a")
	s.Flush(time.Second)
	s.Save("b")
	s.Flush(time.Second)
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func syncDeliver(f func()) { f() }

func TestWorkerRunsInOrderAndDropsStaleAnswers(t *testing.T) {
	var mu sync.Mutex
	var got []string
	deliver := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	w := NewWorker(deliver)
	defer func() { w.Close(); w.Wait() }()
	release := make(chan struct{})
	done := make(chan struct{})
	w.Request(func(ctx context.Context) (any, error) { <-release; return "first", nil },
		func(v any) { got = append(got, v.(string)) }, func(error) { t.Error("failed") })
	w.Request(func(ctx context.Context) (any, error) { return "second", nil },
		func(v any) { got = append(got, v.(string)); close(done) }, func(error) {})
	release <- struct{}{}
	<-done
	// a reset while a request runs: its answer and the queued ones are dropped
	block := make(chan struct{})
	started := make(chan struct{})
	w.Request(func(ctx context.Context) (any, error) { close(started); <-block; return "stale", nil },
		func(v any) { mu.Lock(); got = append(got, "STALE"); mu.Unlock() }, func(error) {})
	w.Request(func(ctx context.Context) (any, error) { return "queued", nil },
		func(any) { got = append(got, "QUEUED") }, func(error) {})
	<-started
	w.Reset()
	close(block)
	fresh := make(chan struct{})
	w.Request(func(ctx context.Context) (any, error) { return "fresh", nil },
		func(v any) { got = append(got, v.(string)); close(fresh) }, func(error) {})
	<-fresh
	mu.Lock()
	defer mu.Unlock()
	want := []string{"first", "second", "fresh"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestWorkerReportsErrorsAndPanics(t *testing.T) {
	w := NewWorker(syncDeliver)
	defer func() { w.Close(); w.Wait() }()
	errs := make(chan error, 2)
	w.Request(func(ctx context.Context) (any, error) { return nil, errors.New("nope") }, func(any) {}, func(e error) { errs <- e })
	w.Request(func(ctx context.Context) (any, error) { panic("x") }, func(any) {}, func(e error) { errs <- e })
	if e := <-errs; e.Error() != "nope" {
		t.Fatal(e)
	}
	var pe *PanicError
	if e := <-errs; !errors.As(e, &pe) {
		t.Fatalf("%T %v", e, e)
	}
}

func TestExplorerTexts(t *testing.T) {
	types := []eln.TypeInfo{{Name: "sample", Label: "Sample"}, {Name: "research_plan", Label: "Research plan"}}
	row := eln.Row{ID: 7, ShortLabel: "A&B", Name: "<x>"}
	if got := ElementText(row); got != "<b>A&amp;B</b>  &lt;x&gt;" {
		t.Fatal(got)
	}
	if got := ElementText(eln.Row{ID: 7, ShortLabel: "S-1"}); got != "<b>S-1</b>" {
		t.Fatal(got)
	}
	if got := ElementText(eln.Row{ID: 7, Name: "n"}); got != "n" {
		t.Fatal(got)
	}
	if got := ElementText(eln.Row{ID: 7}); got != "#7" {
		t.Fatal(got)
	}
	if got := LoadingText(types, "research_plan"); got != "<i>Loading research plans…</i>" {
		t.Fatal(got)
	}
	if got := MoreText(types, "sample", 10, 25); got != "<i>More samples… (10 of 25)</i>" {
		t.Fatal(got)
	}
	if got := ErrorRowText(types, "sample"); got != "<i>Could not load samples: click to try again</i>" {
		t.Fatal(got)
	}
	if got := TypeLabel(types, "wellplate"); got != "Wellplate" {
		t.Fatal(got)
	}
	if got := TypeLabel(types, "device_description"); got != "Device description" {
		t.Fatal(got)
	}
	if Plural("Series") != "Series" || Plural("Screen") != "Screens" {
		t.Fatal("plural")
	}
	if TypesLabel(3, 8) != "Types (3 of 8)" {
		t.Fatal(TypesLabel(3, 8))
	}
	if PagesFor(0) != 0 || PagesFor(10) != 1 || PagesFor(11) != 2 || PagesFor(30) != 3 {
		t.Fatal("pages")
	}
	if Loaded(&eln.PageResult{Page: 3, Items: make([]eln.Row, 4)}) != 24 {
		t.Fatal("loaded")
	}
	if TypeIcon("sample") != "applications-science-symbolic" || TypeIcon("try") != GenericIcon {
		t.Fatal("icons")
	}
}

func TestEnabledOrderFollowsTheTypes(t *testing.T) {
	types := []eln.TypeInfo{{Name: "sample"}, {Name: "reaction"}, {Name: "screen"}}
	got := EnabledOrder(types, []string{"screen", "sample"}, "reaction", true)
	if len(got) != 3 || got[0] != "sample" || got[1] != "reaction" || got[2] != "screen" {
		t.Fatal(got)
	}
	got = EnabledOrder(types, got, "sample", false)
	if len(got) != 2 || got[0] != "reaction" {
		t.Fatal(got)
	}
	if RowOrder(types, "screen") != 2 || RowOrder(types, "zzz") != 3 {
		t.Fatal("order")
	}
}

func TestErrorTextCarriesTheRelease(t *testing.T) {
	text, release := ErrorText(&eln.Error{Msg: "wrong line", Release: "v312.0.1"})
	if text != "wrong line" || release != "v312.0.1" {
		t.Fatal(text, release)
	}
	text, release = ErrorText(errors.New("plain"))
	if text != "plain" || release != "" {
		t.Fatal(text, release)
	}
}

func TestDescribeAndMenu(t *testing.T) {
	node := &eln.Node{ID: i(2), Label: "Main", Path: "A/Main", URL: "http://x/c/2"}
	row := eln.Row{ID: 346, Type: "sample", ShortLabel: "API-12", Name: "Ethanol", UpdatedAt: "u", URL: "http://x/s/346"}
	item := DescribeElement(row, node, "Sample", "icon")
	if item.Text != `sample API-12 "Ethanol" (sample id 346 in collection "A/Main")` {
		t.Fatal(item.Text)
	}
	if item.Label != "API-12 Ethanol" || item.Collection != "A/Main" || item.CollectionID == nil || *item.CollectionID != 2 || item.UpdatedAt != "u" {
		t.Fatalf("%+v", item)
	}
	if got := DescribeElement(eln.Row{ID: 5}, node, "Sample", "").Label; got != "#5" {
		t.Fatal(got)
	}
	coll := DescribeCollection(node, "folder")
	if coll.Kind != KindCollection || coll.Label != "A/Main" || coll.TypeLabel != "Collection" || coll.Name != "Main" {
		t.Fatalf("%+v", coll)
	}
	entries := MenuEntries(item, true)
	if len(entries) != 3 || entries[0].Label != "Open in Chemotion" || entries[1].Label != "Copy link" || entries[2].Label != "Mention in message" {
		t.Fatal(entries)
	}
	if got := MenuEntries(Item{}, false); len(got) != 0 {
		t.Fatal(got)
	}
	rows := DetailRows(item)
	if len(rows) == 0 || rows[0].Label != "Type" || rows[0].Value != "Sample" {
		t.Fatal(rows)
	}
	if !SearchMatches("eth", "API-12", "Ethanol") || SearchMatches("zzz", "API-12", "Ethanol") {
		t.Fatal("search")
	}
	if CollectionID(nil) != "" || CollectionID(i(9)) != "9" {
		t.Fatal("collection id")
	}
}

func i(n int64) *int64 { return &n }

func TestNavTrailAndBackLabels(t *testing.T) {
	n := NewNav()
	sample := Item{Kind: KindElement, Type: "sample", ID: i(1), Label: "S-1 Water", Collection: "Main", CollectionID: i(2), UpdatedAt: "u"}
	n.SetItems([]Item{sample})
	if DetailTarget(n.Items) == nil || DetailTarget([]Item{sample, sample}) != nil || DetailTarget([]Item{{Kind: KindCollection}}) != nil {
		t.Fatal("detail target")
	}
	num, cached := n.Open(sample, false)
	if cached != nil || !n.Fresh(num) {
		t.Fatal("first open")
	}
	model := &Model{Title: "S-1 · Water"}
	n.Store(sample, model)
	n.Rendered(sample, model.Title, false)
	// a second open of the same (type, id, updated_at) comes from the cache; refresh drops it
	if num2, c := n.Open(sample, false); c != model || n.Fresh(num) || !n.Fresh(num2) {
		t.Fatal("cache")
	}
	if _, c := n.Open(sample, true); c != nil {
		t.Fatal("refresh must drop the cache")
	}
	n.Rendered(sample, model.Title, false)
	if n.ShowsBack(false) {
		t.Fatal("no back button without a trail")
	}
	link, ok := n.LinkItem(Target{Type: "sample", ID: 9}, "")
	if !ok || link.Label != "sample 9" || !link.Linked || link.Collection != "Main" || *link.CollectionID != 2 {
		t.Fatalf("%+v %v", link, ok)
	}
	if !n.ShowsBack(false) {
		t.Fatal("trail gives a back button")
	}
	if l, tip := n.BackLabel(); l != "S-1 · Water" || tip != "S-1 · Water" {
		t.Fatal(l, tip)
	}
	n.Rendered(link, "Nine", false)
	long, ok := n.LinkItem(Target{Type: "reaction", ID: 3}, "a very long label that goes beyond the forty character limit of the button")
	if !ok {
		t.Fatal("second link")
	}
	l, tip := n.BackLabel()
	if tip != "Nine" || l != "Nine" {
		t.Fatal(l, tip)
	}
	_ = long
	back, _, ok := n.GoBack()
	if !ok || back.Type != "sample" || *back.ID != 9 {
		t.Fatalf("%+v", back)
	}
	back, _, ok = n.GoBack()
	if !ok || *back.ID != 1 {
		t.Fatalf("%+v", back)
	}
	if _, _, ok := n.GoBack(); ok {
		t.Fatal("without a trail back means the cards")
	}
	if l, tip := n.BackLabel(); l != "All selected" || tip != "All selected" {
		t.Fatal(l, tip)
	}
	n.Rendered(sample, "x", false)
	n.Trail = append(n.Trail, TrailEntry{Title: "0123456789012345678901234567890123456789ABC"})
	if l, _ := n.BackLabel(); len([]rune(l)) != 40 || l[len(l)-3:] != "…" {
		t.Fatal(l)
	}
	if _, ok := NewNav().LinkItem(Target{Type: "sample", ID: 1}, ""); ok {
		t.Fatal("no link without a current view")
	}
}

func TestLinkedTextUsesTheModel(t *testing.T) {
	short, name := "TST-2", "Water"
	item := Item{Kind: KindElement, Type: "sample", ID: i(2), Linked: true, Collection: "Main", CollectionID: i(1)}
	got := LinkedText(item, &Model{Title: "TST-2 · Water", ShortLabel: &short, Name: &name})
	want := `sample TST-2 "Water" (sample id 2 in collection "Main")`
	if got != want {
		t.Fatal(got)
	}
	item.Text = "own"
	if LinkedText(item, nil) != "own" {
		t.Fatal("own text wins")
	}
	if LinkedText(Item{Type: "sample", ID: i(2)}, &Model{}) != "" {
		t.Fatal("not linked: no text")
	}
}

func TestParseModelReadsEveryKind(t *testing.T) {
	model := views.Model{"type": "sample", "id": 5, "title": "T", "subtitle": "S", "url": "u", "short_label": "A", "name": nil,
		"image": views.SVG("<svg/>"), "notes": []string{"n"}, "sections": []views.Section{
			{"title": "F", "kind": "fields", "rows": []map[string]any{{"label": "l", "value": "v", "unit": "mg"}}},
			{"title": "T", "kind": "table", "columns": []string{"a", "b"}, "rows": [][]string{{"1", "2"}},
				"targets": []views.Target{{"type": "sample", "id": 4}}},
			{"title": "X", "kind": "text", "text": "plain", "markup": "<b>b</b>"},
			{"title": "I", "kind": "image", "image": views.Image{Mime: "image/png", Data: "AA==", Encoding: "base64"}},
			{"title": "Analyses", "kind": "analyses", "analyses": []map[string]any{{"id": 12, "name": "NMR", "kind": "1H NMR", "status": "ok",
				"text": "t", "markup": "m", "preview": true, "preview_attachment": 77, "datasets": []map[string]any{{"id": 3, "name": "ds",
					"instrument": "Bruker", "rows": []map[string]any{{"label": "a", "value": "b", "unit": ""}},
					"files": []map[string]any{{"id": 40, "name": "x.jdx", "size": 2048, "mime": "chemical/x-jcamp-dx", "thumb": true},
						{"id": 41, "name": "y", "size": nil, "mime": "", "thumb": false}}}}}}},
		}}
	m, err := ParseModel(model)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "T" || m.Subtitle != "S" || m.URL != "u" || m.ShortLabel == nil || *m.ShortLabel != "A" || m.Name != nil || m.Image == nil || m.Image.Data != "<svg/>" {
		t.Fatalf("%+v", m)
	}
	if len(m.Sections) != 5 || len(m.Notes) != 1 {
		t.Fatalf("%d sections", len(m.Sections))
	}
	if f := m.Sections[0].Fields[0]; f.Text() != "v mg" {
		t.Fatal(f)
	}
	tab := m.Sections[1]
	if len(tab.Columns) != 2 || tab.Cells[0][1] != "2" || tab.Targets[0] == nil || tab.Targets[0].ID != 4 {
		t.Fatalf("%+v", tab)
	}
	if m.Sections[2].Markup != "<b>b</b>" || m.Sections[3].Image.Encoding != "base64" {
		t.Fatal("text/image")
	}
	a := m.Sections[4].Analyses[0]
	if a.ID != 12 || a.Title() != "NMR · 1H NMR · ok" || a.PreviewAttachment != 77 || !a.Preview {
		t.Fatalf("%+v", a)
	}
	files := a.Datasets[0].Files
	if files[0].Size != 2048 || !files[0].Thumb || files[1].Size != -1 {
		t.Fatalf("%+v", files)
	}
}

func TestImageHelpers(t *testing.T) {
	if _, ok := DecodeImage(nil); ok {
		t.Fatal("nil")
	}
	if raw, ok := DecodeImage(&Image{Data: "<svg/>"}); !ok || string(raw) != "<svg/>" {
		t.Fatal("svg")
	}
	if raw, ok := DecodeImage(&Image{Data: "aGk=", Encoding: "base64"}); !ok || string(raw) != "hi" {
		t.Fatal("base64")
	}
	if _, ok := DecodeImage(&Image{Data: "!!", Encoding: "base64"}); ok {
		t.Fatal("broken base64")
	}
	for _, c := range []struct{ w, h, mw, mh, ew, eh int }{
		{200, 100, 400, 300, 200, 100}, // never up
		{800, 400, 400, 300, 400, 200}, // by width
		{300, 600, 400, 300, 150, 300}, // by height
		{800, 400, 10, 300, 40, 20},    // a narrow room counts as 40
	} {
		if w, h := FitSize(c.w, c.h, c.mw, c.mh); w != c.ew || h != c.eh {
			t.Fatalf("%v -> %d x %d", c, w, h)
		}
	}
}

// Reset must not cancel the running request (a download from the Details panel); Close does.
func TestResetLetsTheRunningRequestFinish(t *testing.T) {
	w := NewWorker(func(f func()) { f() })
	defer w.Close()
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	w.Request(func(ctx context.Context) (any, error) {
		close(started)
		select {
		case <-release:
			finished <- nil
		case <-ctx.Done():
			finished <- ctx.Err()
		}
		return nil, nil
	}, func(any) {}, func(error) {})
	<-started
	w.Reset()
	close(release)
	if err := <-finished; err != nil {
		t.Fatalf("Reset cancelled the running request: %v", err)
	}
}
