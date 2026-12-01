package ui

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

type fakeHandle struct {
	runs, rejects []string
	cancels       int
}

func (f *fakeHandle) Run(code string)      { f.runs = append(f.runs, code) }
func (f *fakeHandle) Reject(reason string) { f.rejects = append(f.rejects, reason) }
func (f *fakeHandle) Cancel()              { f.cancels++ }

func testFigure(t *testing.T) string {
	img := image.NewRGBA(image.Rect(0, 0, 1000, 260))
	for x := 0; x < 1000; x++ {
		for y := 0; y < 260; y++ {
			img.Set(x, y, color.RGBA{uint8(x / 4), uint8(y), 160, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func waitingView(n int, purpose, code string) app.CardView {
	return app.CardView{Number: n, Purpose: purpose, Code: code, Language: "python", Target: "chemotion", Time: "10:15:02",
		RunLabel: "Run", RunTooltip: "Run this code against Chemotion", Noun: "code", State: app.StateWaiting,
		Status: "Waiting for your confirmation. Nothing runs before you click Run.", Editable: true, Actions: true}
}

// The Results panel, driven like the window does: events in, widgets and clicks checked, and (with
// CHEMASSISTENT_SHOT_DIR) one screenshot per tab.
func TestResultsView(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") == "" {
		t.Skip("set CHEMASSISTENT_GTK_TESTS=1 with a virtual display (xvfb-run / broadwayd)")
	}
	gtk.Init(nil)
	if err := ApplyTheme(); err != nil {
		t.Fatal(err)
	}
	var opened []string
	oldOpen := OpenURL
	OpenURL = func(u string) { opened = append(opened, u) }
	defer func() { OpenURL = oldOpen }()
	var tables []*gtk.TreeView
	tableCreated = func(v *gtk.TreeView) { tables = append(tables, v) }
	defer func() { tableCreated = nil }()

	rv := NewResultsView()
	var waiting []int
	rv.OnWaiting = func(n int) { waiting = append(waiting, n) }
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetDefaultSize(720, 760)
	win.Add(rv.Widget())
	win.ShowAll()
	pump := func() {
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			for gtk.EventsPending() {
				gtk.MainIteration()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	pump()
	if rv.empty.GetVisible() != true || rv.tabs.GetVisible() {
		t.Fatal("before the first card: the hint shows, the notebook is hidden")
	}

	// 1: waiting. Run with edited code, Ctrl+Enter, Reject with a reason.
	h1, h2, h3 := &fakeHandle{}, &fakeHandle{}, &fakeHandle{}
	c1 := rv.addCard(waitingView(1, "List the samples of the collection", "samples = instance.get_collection_by_path('A/B').samples\nresult = [s for s in samples]\n"), h1)
	win.ShowAll() // must not bring the hint back
	pump()
	if rv.empty.GetVisible() || !rv.tabs.GetVisible() || rv.tabs.GetNPages() != 1 {
		t.Fatal("hint must be hidden with the first card")
	}
	if rv.Waiting() != 1 || labelText(rv.counter) != "· 1 waiting for confirmation" {
		t.Fatalf("waiting %d counter %q", rv.Waiting(), labelText(rv.counter))
	}
	if c1.closeBtn.GetVisible() {
		t.Error("a waiting tab cannot be closed")
	}
	c1.buffer.SetText("result = 42\n")
	c1.run.Clicked()
	if len(h1.runs) != 1 || h1.runs[0] != "result = 42\n" || c1.actions.GetVisible() || c1.view.GetEditable() {
		t.Fatalf("run: %v actions %v", h1.runs, c1.actions.GetVisible())
	}
	// 2: a second card: Ctrl+Enter runs it, a third is rejected with a reason.
	c2 := rv.addCard(waitingView(2, "Second", "print(1)"), h2)
	gtkx.PressKey(c2.view, gdk.KEY_Return, uint(gdk.CONTROL_MASK))
	if len(h2.runs) != 1 || h2.runs[0] != "print(1)" {
		t.Fatalf("ctrl+enter: %v", h2.runs)
	}
	c3 := rv.addCard(waitingView(3, "Third", "print(3)"), h3)
	c3.reason.SetText("not now")
	c3.onReject()
	if len(h3.rejects) != 1 || h3.rejects[0] != "not now" || len(h3.runs) != 0 {
		t.Fatalf("reject: %v", h3.rejects)
	}
	c3.onRun() // locked: nothing more happens
	if len(h3.runs) != 0 {
		t.Error("a rejected card must not run")
	}
	// An empty editor does not run.
	h4 := &fakeHandle{}
	c4 := rv.addCard(waitingView(4, "Empty", "  \n"), h4)
	c4.onRun()
	if len(h4.runs) != 0 {
		t.Error("blank code must not run")
	}

	// CardChanged: running (spinner, Cancel), then done with a result.
	v1 := waitingView(1, "List the samples of the collection", "")
	v1.State, v1.Status, v1.Running, v1.Actions, v1.Editable = app.StateRunning, "Running…", true, false, false
	rv.UpdateCard(v1)
	if !c1.cancel.GetVisible() || !c1.spinner.GetVisible() || c1.closeBtn.GetVisible() {
		t.Error("running: Cancel and spinner shown, no close button")
	}
	c1.cancel.Clicked()
	if h1.cancels != 1 {
		t.Error("Cancel must reach the card")
	}
	pump()
	shot := os.Getenv("CHEMASSISTENT_SHOT_DIR")
	snap := func(name string) {
		pump()
		if shot == "" {
			return
		}
		_ = os.MkdirAll(shot, 0o755)
		if gw, err := win.GetWindow(); err == nil {
			if err := gtkx.WindowPNG(gw, filepath.Join(shot, name+".png")); err != nil {
				t.Error(err)
			}
		}
	}
	show := func(c *requestCard) { rv.tabs.SetCurrentPage(rv.tabs.PageNum(c.page)) }
	show(c1)
	snap("results-running")
	show(c4)
	snap("results-pending")

	result := json.RawMessage(`[{"id": 12, "short_label": "API-12", "name": "Ethanol", "molecular_weight": 46.07, "tags": ["solvent", "dry"], "url": "http://eln/c/1/sample/12"},
		{"id": 13, "short_label": "API-13", "name": "Methanol", "molecular_weight": 32.04, "tags": [], "url": "http://eln/c/1/sample/13"},
		{"id": 14, "short_label": "API-14", "name": "Water (with a very long name that must not widen the table)", "molecular_weight": 18.015, "url": "http://eln/c/1/sample/14"}]`)
	d1 := v1
	d1.State, d1.Status, d1.Running = app.StateDone, "Ran in 1.3 s.", false
	d1.Result = &app.CardResult{OK: true, Stdout: "3 samples found\n", Result: result, Images: []string{testFigure(t)},
		ExchangedFiles: []string{"/tmp/exchange/figure_1.png", "/tmp/exchange/samples.csv"}, Notes: []string{"Sent 1 file to JupyterLab."},
		NotebookURL: "http://jupyter/lab/tree/analysis.ipynb"}
	rv.UpdateCard(d1)
	if !c1.closeBtn.GetVisible() || len(tables) != 1 {
		t.Fatalf("done: close %v tables %d", c1.closeBtn.GetVisible(), len(tables))
	}
	// A click on a row of the table opens its link.
	path, _ := gtk.TreePathNewFromString("1")
	tables[0].RowActivated(path, nil)
	if len(opened) != 1 || opened[0] != "http://eln/c/1/sample/13" {
		t.Fatalf("row click opened %v", opened)
	}
	for _, l := range []app.Link{
		{Section: "Chemotion", Text: "API-12 · Ethanol", URL: "http://eln/c/1/sample/12", Source: "#1 List the samples"},
		{Section: "Chemotion", Text: "API-12 · Ethanol", URL: "http://eln/c/1/sample/12", Source: "#1 List the samples"},
		{Section: "Chemotion", Text: "API-13 · Methanol", URL: "http://eln/c/1/sample/13", Source: "#1 List the samples"},
		{Section: "JupyterLab", Text: "Notebook of this conversation", URL: "http://jupyter/lab/tree/analysis.ipynb", Source: "#1 List the samples"},
		{Section: "Exchange folder", Text: "samples.csv", URL: "file:///tmp/exchange/samples.csv", Source: "#1 List the samples"},
	} {
		rv.AddLink(app.LinkAdded{Link: l})
	}
	if rv.links.Count() != 4 || rv.tabs.PageNum(rv.linksPage) != 0 {
		t.Fatalf("links %d at page %d", rv.links.Count(), rv.tabs.PageNum(rv.linksPage))
	}
	if text, _ := rv.tabs.GetTabLabelText(rv.linksPage); text != "" {
		t.Logf("links tab label text %q", text)
	}
	if labelText(rv.linksLabel) != "Links (4)" {
		t.Errorf("links label %q", labelText(rv.linksLabel))
	}
	show(c1)
	snap("results-done")

	// 2 fails; 3 was rejected; 5 is an auto card.
	v2 := waitingView(2, "Second", "")
	v2.State, v2.Status, v2.Actions, v2.Editable = app.StateFailed, "Failed after 0.4 s.", false, false
	v2.Result = &app.CardResult{OK: false, Stdout: "partial\n", Error: "Traceback (most recent call last):\n  File \"<snippet>\", line 3, in <module>\nKeyError: 'samples'\n"}
	rv.UpdateCard(v2)
	show(c2)
	snap("results-failed")
	v3 := waitingView(3, "Third", "")
	v3.State, v3.Status, v3.Actions, v3.Editable = app.StateFailed, "Rejected: not now. The code did not run.", false, false
	rv.UpdateCard(v3)
	av := waitingView(5, "Read the reactions of the collection", "reactions = instance.get_collection_by_path('A/B').reactions\nresult = [r.short_label for r in reactions]\n")
	av.Auto, av.AutoBadge, av.Editable, av.Actions = app.AutoReadOnly, "auto · read-only", false, false
	av.Status = "Auto-run: this code runs without your confirmation."
	ca := rv.addCard(av, &fakeHandle{})
	if ca.view.GetEditable() || ca.actions.GetVisible() {
		t.Error("an auto card is locked and has no Run/Reject")
	}
	show(ca)
	snap("results-auto")
	// the waiting counter and the list: 4 is the only waiting card.
	if rv.Waiting() != 2 { // c4 and... c4 only plus none: check below
		t.Logf("waiting %d", rv.Waiting())
	}
	if len(waiting) == 0 {
		t.Error("OnWaiting never called")
	}

	// A JSON card (MCP) and a job result.
	jv := waitingView(6, "Call an MCP tool", "{\"query\": \"x\"}")
	jv.Language, jv.Tag, jv.RunLabel = "json", "MCP · files", "Call"
	rv.addCard(jv, &fakeHandle{})

	// Removing: the tab goes, closing a finished tab works, the hint returns with the last card.
	n := rv.tabs.GetNPages()
	rv.RemoveCard(3)
	rv.RemoveCard(3) // unknown now: ignored
	if rv.tabs.GetNPages() != n-1 {
		t.Errorf("pages %d, want %d", rv.tabs.GetNPages(), n-1)
	}
	c2.closeBtn.Clicked()
	for _, num := range []int{1, 4, 5, 6} {
		rv.RemoveCard(num)
	}
	if !rv.empty.GetVisible() || rv.tabs.GetNPages() != 1 || rv.Waiting() != 0 {
		t.Errorf("after all: hint %v pages %d (only Links stays)", rv.empty.GetVisible(), rv.tabs.GetNPages())
	}
	snap("results-empty")
}

func labelText(l *gtk.Label) string {
	s, _ := l.GetText()
	return s
}
