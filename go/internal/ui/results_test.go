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
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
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

// The code cards inline in the chat, driven like the window does: events in, widgets and clicks checked,
// and (with CHEMASSISTENT_SHOT_DIR) screenshots.
func TestInlineCards(t *testing.T) {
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

	chat, err := NewChatPanel(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetDefaultSize(820, 900)
	win.Add(chat)
	win.ShowAll()
	pump := func() {
		deadline := time.Now().Add(400 * time.Millisecond)
		for time.Now().Before(deadline) {
			for gtk.EventsPending() {
				gtk.MainIteration()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	pump()
	add := func(v app.CardView, h CardHandle) *requestCard {
		chat.AddCard(app.CardAdded{Card: v}, false)
		c := chat.Card(v.Number)
		c.handle = h
		return c
	}

	chat.AddUser("List the samples of A/B", nil, nil)
	h1, h2, h3 := &fakeHandle{}, &fakeHandle{}, &fakeHandle{}
	c1 := add(waitingView(1, "List the samples of the collection", "samples = instance.get_collection_by_path('A/B').samples\nresult = [s for s in samples]\n"), h1)
	pump()
	if !c1.expander.GetExpanded() || !c1.actions.GetVisible() {
		t.Fatal("a card that waits for the user is open and has its buttons")
	}
	c1.buffer.SetText("result = 42\n")
	c1.run.Clicked()
	if len(h1.runs) != 1 || h1.runs[0] != "result = 42\n" || c1.actions.GetVisible() || c1.view.GetEditable() {
		t.Fatalf("run: %v actions %v", h1.runs, c1.actions.GetVisible())
	}
	// a second card: Ctrl+Enter runs it, a third is rejected with a reason
	c2 := add(waitingView(2, "Second", "print(1)"), h2)
	gtkx.PressKey(c2.view, gdk.KEY_Return, uint(gdk.CONTROL_MASK))
	if len(h2.runs) != 1 || h2.runs[0] != "print(1)" {
		t.Fatalf("ctrl+enter: %v", h2.runs)
	}
	c3 := add(waitingView(3, "Third", "print(3)"), h3)
	c3.reason.SetText("not now")
	c3.onReject()
	if len(h3.rejects) != 1 || h3.rejects[0] != "not now" || len(h3.runs) != 0 {
		t.Fatalf("reject: %v", h3.rejects)
	}
	c3.onRun() // locked: nothing more happens
	if len(h3.runs) != 0 {
		t.Error("a rejected card must not run")
	}
	h4 := &fakeHandle{}
	c4 := add(waitingView(4, "Empty", "  \n"), h4)
	c4.onRun()
	if len(h4.runs) != 0 {
		t.Error("blank code must not run")
	}

	// running (spinner, Cancel), then done with a result below the code
	v1 := waitingView(1, "List the samples of the collection", "")
	v1.State, v1.Status, v1.Running, v1.Actions, v1.Editable = app.StateRunning, "Running…", true, false, false
	chat.UpdateCard(v1)
	if !c1.cancel.GetVisible() || !c1.spinner.GetVisible() || labelText(c1.headStatus) != "Running…" {
		t.Error("running: Cancel and spinner shown, the header says so")
	}
	c1.cancel.Clicked()
	if h1.cancels != 1 {
		t.Error("Cancel must reach the card")
	}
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
	snap("inline-waiting")
	result := json.RawMessage(`[{"id": 12, "short_label": "API-12", "name": "Ethanol", "molecular_weight": 46.07, "tags": ["solvent", "dry"], "url": "http://eln/c/1/sample/12"},
		{"id": 13, "short_label": "API-13", "name": "Methanol", "molecular_weight": 32.04, "tags": [], "url": "http://eln/c/1/sample/13"},
		{"id": 14, "short_label": "API-14", "name": "Water (with a very long name that must not widen the table)", "molecular_weight": 18.015, "url": "http://eln/c/1/sample/14"}]`)
	d1 := v1
	d1.State, d1.Status, d1.Running = app.StateDone, "Ran in 1.3 s.", false
	d1.Result = &app.CardResult{OK: true, Stdout: "3 samples found\n", Result: result, Images: []string{testFigure(t)},
		ExchangedFiles: []string{"/tmp/exchange/figure_1.png", "/tmp/exchange/samples.csv"}, Notes: []string{"Sent 1 file to JupyterLab."},
		NotebookURL: "http://jupyter/lab/tree/analysis.ipynb"}
	chat.UpdateCard(d1)
	if !c1.resultSet || len(tables) != 1 || c1.state != app.StateDone {
		t.Fatalf("done: result %v tables %d state %s", c1.resultSet, len(tables), c1.state)
	}
	chat.UpdateCard(d1) // a repeated snapshot adds nothing
	if len(tables) != 1 {
		t.Fatal("the result is shown once")
	}
	path, _ := gtk.TreePathNewFromString("1")
	tables[0].RowActivated(path, nil)
	if len(opened) != 1 || opened[0] != "http://eln/c/1/sample/13" {
		t.Fatalf("row click opened %v", opened)
	}
	snap("inline-result")

	// 2 fails; 3 was rejected
	v2 := waitingView(2, "Second", "")
	v2.State, v2.Status, v2.Actions, v2.Editable = app.StateFailed, "Failed after 0.4 s.", false, false
	v2.Result = &app.CardResult{OK: false, Stdout: "partial\n", Error: "Traceback (most recent call last):\n  File \"<snippet>\", line 3, in <module>\nKeyError: 'samples'\n"}
	chat.UpdateCard(v2)
	v3 := waitingView(3, "Third", "")
	v3.State, v3.Status, v3.Actions, v3.Editable = app.StateFailed, "Rejected: not now. The code did not run.", false, false
	chat.UpdateCard(v3)
	// an auto card stays collapsed, locked and without buttons
	av := waitingView(5, "Read the reactions of the collection", "reactions = instance.get_collection_by_path('A/B').reactions\nresult = [r.short_label for r in reactions]\n")
	av.Auto, av.AutoBadge, av.Editable, av.Actions = app.AutoReadOnly, "auto · read-only", false, false
	av.Status = "Auto-run: this code runs without your confirmation."
	ca := add(av, &fakeHandle{})
	if ca.expander.GetExpanded() || ca.view.GetEditable() || ca.actions.GetVisible() {
		t.Error("an auto card is collapsed, locked and has no Run/Reject")
	}
	chat.StreamText("The table above has **3 samples**.")
	snap("inline-auto-collapsed")

	// a JSON card (MCP)
	jv := waitingView(6, "Call an MCP tool", "{\"query\": \"x\"}")
	jv.Language, jv.Tag, jv.RunLabel = "json", "MCP · files", "Call"
	add(jv, &fakeHandle{})
	snap("inline-all")
}

// A card of a saved conversation is the same widget without buttons, collapsed; its result is below the
// code when it is opened.
func TestReplayedCardsAreReadOnly(t *testing.T) {
	gtkTest(t)
	chat, err := NewChatPanel(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := waitingView(1, "List the samples", "result = [1]")
	done.State, done.Status, done.Actions, done.Editable = app.StateDone, "Ran in 0.8 s.", false, false
	done.Result = &app.CardResult{OK: true, Stdout: "ok\n", Result: json.RawMessage(`[{"id": 1, "name": "A"}]`), Images: []string{testFigure(t)}}
	rejected := waitingView(2, "Delete things", "instance.delete()")
	rejected.State, rejected.Status, rejected.Actions, rejected.Editable = "rejected", "Rejected: no.", false, false
	items := []replay.Item{
		{Kind: "user", Text: "list them"},
		{Kind: "card", Card: &done},
		{Kind: "card", Card: &rejected},
		{Kind: "card"}, // without a card: nothing
		{Kind: "assistant", Text: "Here they are."},
	}
	chat.Replay(items)
	var cards []*requestCard
	for _, it := range items {
		for _, w := range chat.replayWidgets(it) {
			if c, ok := w.(*requestCard); ok {
				cards = append(cards, c)
			}
		}
	}
	if len(cards) != 2 {
		t.Fatalf("%d replayed cards", len(cards))
	}
	for _, c := range cards {
		if c.expander.GetExpanded() || c.view.GetEditable() || c.actions.GetVisible() || c.spinner.GetVisible() {
			t.Errorf("card %d: collapsed, locked, no buttons expected", c.number)
		}
	}
	if !cards[0].resultSet || cards[1].resultSet || cards[0].state != app.StateDone || cards[1].state != "rejected" {
		t.Errorf("states %s/%s, result %v/%v", cards[0].state, cards[1].state, cards[0].resultSet, cards[1].resultSet)
	}
	if labelText(cards[0].headStatus) != "Ran in 0.8 s." || labelText(cards[1].headStatus) != "Rejected: no." {
		t.Errorf("header status %q / %q", labelText(cards[0].headStatus), labelText(cards[1].headStatus))
	}
	if replay.Chunk(items) != 5 {
		t.Errorf("chunk %d", replay.Chunk(items))
	}
}

// G18: a chemotion_ tool card says which tool it is; a destructive one is marked.
func TestChemotionToolCardHeader(t *testing.T) {
	gtkTest(t)
	chat, err := NewChatPanel(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	read := waitingView(1, "List", "result = 1")
	read.ChemotionTool, read.Effect, read.Tag = "list_collections", "read", app.ChemotionTag("list_collections")
	del := waitingView(2, "Delete", "instance.delete()")
	del.ChemotionTool, del.Effect, del.Tag = "delete_collection", "destructive", app.ChemotionTag("delete_collection")
	plain := waitingView(3, "Plain", "result = 2")
	cards := map[int]*requestCard{}
	for _, v := range []app.CardView{read, del, plain} {
		chat.AddCard(app.CardAdded{Card: v}, false)
		cards[v.Number] = chat.Card(v.Number)
	}
	if cards[1].tag == nil || labelText(cards[1].tag) != "chemotion · list_collections" || hasClass(cards[1].tag, "request-destructive") {
		t.Error("read tool card header")
	}
	if cards[2].tag == nil || labelText(cards[2].tag) != "chemotion · delete_collection" ||
		!hasClass(cards[2].tag, "request-destructive") || !hasClass(cards[2].Box, "destructive") {
		t.Error("destructive tool card must be marked")
	}
	if cards[3].tag != nil {
		t.Error("a plain code card has no tag")
	}
}

func hasClass(w gtk.IWidget, css string) bool {
	ctx, err := w.ToWidget().GetStyleContext()
	return err == nil && ctx.HasClass(css)
}

func labelText(l *gtk.Label) string {
	s, _ := l.GetText()
	return s
}
