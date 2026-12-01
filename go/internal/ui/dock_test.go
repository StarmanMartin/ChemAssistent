package ui

import (
	"testing"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/docklayout"
)

func newTestDock(t *testing.T, saved any) (*Dock, *[]docklayout.Layout, *gtk.Window) {
	t.Helper()
	gtkTest(t)
	var changes []docklayout.Layout
	d, err := NewDock(docklayout.Normalize(saved, Panels), func(l docklayout.Layout) { changes = append(changes, l) })
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range Panels {
		lbl, _ := gtk.LabelNew("content of " + p.ID)
		d.AddPanel(p.ID, panelInfo[p.ID][0], panelInfo[p.ID][1], panelInfo[p.ID][2], lbl)
	}
	win, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	win.SetDefaultSize(1200, 800)
	win.Add(d)
	win.ShowAll()
	d.ShowAll()
	t.Cleanup(win.Destroy)
	pumpFor(150 * time.Millisecond)
	d.ApplySizes(1200, 800)
	pumpFor(450 * time.Millisecond)
	changes = nil
	return d, &changes, win
}

func TestDockDefaultZonesAndSizes(t *testing.T) {
	d, changes, _ := newTestDock(t, nil)
	for id, zone := range map[string]string{"conversation": "bottom", "results": "right", "explorer": "left", "details": "center"} {
		if got := d.ZoneOf(id); got != zone {
			t.Errorf("%s in %q, want %q", id, got, zone)
		}
	}
	for _, zone := range docklayout.Zones {
		if !d.ZoneVisible(zone) {
			t.Errorf("zone %s must be shown", zone)
		}
	}
	// the panes follow the layout's fractions (22 % left, 32 % right, 40 % bottom)
	w, h := d.GetAllocatedWidth(), d.GetAllocatedHeight()
	want := docklayout.PositionsFromFractions(docklayout.DefaultSizes(), float64(w), float64(h))
	if got := d.top.GetPosition(); got != want.Top {
		t.Errorf("left pane at %d, want %d", got, want.Top)
	}
	if got := d.outer.GetPosition(); got != want.Outer {
		t.Errorf("bottom pane at %d, want %d", got, want.Outer)
	}
	if got := d.inner.GetPosition(); got != want.Inner {
		t.Errorf("right pane at %d, want %d", got, want.Inner)
	}
	if len(*changes) != 0 {
		t.Fatalf("positions we set ourselves are no change of the user's: %d reports", len(*changes))
	}
}

func TestDockMoveAMovesThePanelAndReports(t *testing.T) {
	d, changes, _ := newTestDock(t, nil)
	d.Move("details", "right")
	pumpFor(100 * time.Millisecond)
	if d.ZoneOf("details") != "right" {
		t.Fatalf("details is in %q", d.ZoneOf("details"))
	}
	if len(*changes) == 0 {
		t.Fatal("a move must be reported")
	}
	last := (*changes)[len(*changes)-1]
	if got := last.Zones["right"]; len(got) != 2 || got[0] != "results" || got[1] != "details" {
		t.Fatalf("right zone = %v", got)
	}
	if len(last.Zones["center"]) != 0 {
		t.Fatalf("center = %v", last.Zones["center"])
	}
	if last.Current["right"] != "details" {
		t.Fatalf("the moved panel is the shown tab: %v", last.Current)
	}
	// the center zone is empty now: not shown, its button greyed out
	if d.ZoneVisible("center") {
		t.Fatal("an empty zone is not shown")
	}
	buttons := d.ToggleButtons()
	if buttons[1].GetSensitive() || buttons[1].GetActive() {
		t.Fatal("the empty zone's button must be insensitive and off")
	}
	if tip, _ := buttons[1].GetTooltipText(); tip != "Empty: drag a panel here" {
		t.Fatalf("tooltip %q", tip)
	}
	// "Move to Left" through the tab menu's code path, then Move back to center
	d.Move("details", "center")
	pumpFor(100 * time.Millisecond)
	if d.ZoneOf("details") != "center" || !d.ZoneVisible("center") {
		t.Fatal("moved back")
	}
}

func TestDockHideShowZonesAndLastZoneStays(t *testing.T) {
	d, changes, _ := newTestDock(t, nil)
	btn := d.ToggleButtons()[0] // left
	if !btn.GetActive() {
		t.Fatal("the left button shows an open zone")
	}
	btn.SetActive(false) // the user's click
	pumpFor(100 * time.Millisecond)
	if d.ZoneVisible("left") || d.zones["left"].GetVisible() {
		t.Fatal("left must be hidden")
	}
	last := (*changes)[len(*changes)-1]
	if len(last.Hidden) != 1 || last.Hidden[0] != "left" {
		t.Fatalf("hidden = %v", last.Hidden)
	}
	// hide all but one: the last visible zone stays and its button is insensitive
	for _, zone := range []string{"center", "right"} {
		if !d.SetZoneVisible(zone, false) {
			t.Fatalf("hiding %s should work", zone)
		}
	}
	if d.SetZoneVisible("bottom", false) {
		t.Fatal("the last visible zone must stay")
	}
	if d.ToggleButtons()[3].GetSensitive() {
		t.Fatal("the last zone's button must be insensitive")
	}
	if tip, _ := d.ToggleButtons()[3].GetTooltipText(); tip != "The bottom container is the last one visible" {
		t.Fatalf("tooltip %q", tip)
	}
	// ShowAll of the window does not bring hidden zones back
	d.ShowAll()
	if d.zones["left"].GetVisible() || d.zones["right"].GetVisible() {
		t.Fatal("ShowAll brought a hidden zone back")
	}
	d.SetZoneVisible("left", true)
	if !d.ZoneVisible("left") || !d.zones["left"].GetVisible() {
		t.Fatal("left shown again")
	}
}

func TestDockPresentShowsHiddenZoneAndReportsOnlyChanges(t *testing.T) {
	d, changes, _ := newTestDock(t, nil)
	d.Present("results") // already shown, current: nothing changed
	pumpFor(50 * time.Millisecond)
	if len(*changes) != 0 {
		t.Fatalf("a no-op present reported %d changes", len(*changes))
	}
	d.SetZoneVisible("right", false)
	*changes = nil
	d.Present("results")
	pumpFor(50 * time.Millisecond)
	if !d.ZoneVisible("right") || len(*changes) != 1 {
		t.Fatalf("present must show the zone and report once (%d)", len(*changes))
	}
}

func TestDockKeepsSavedLayoutTabsAndSizes(t *testing.T) {
	saved := map[string]any{
		"zones":   map[string]any{"left": []any{"details", "explorer"}, "center": []any{"conversation"}, "right": []any{"results"}, "bottom": []any{}},
		"current": map[string]any{"left": "explorer"},
		"hidden":  []any{"right"},
		"sizes":   map[string]any{"left": 0.3, "right": 0.25, "bottom": 0.4},
	}
	d, _, _ := newTestDock(t, saved)
	if d.ZoneOf("details") != "left" || d.ZoneOf("conversation") != "center" {
		t.Fatal("zones from the saved layout")
	}
	if d.ZoneVisible("right") || d.ZoneVisible("bottom") {
		t.Fatal("right is hidden by the user, bottom is empty")
	}
	l := d.Layout()
	if l.Current["left"] != "explorer" || l.Zones["left"][0] != "details" || l.Zones["left"][1] != "explorer" {
		t.Fatalf("layout %+v", l)
	}
	if l.Hidden[0] != "right" || l.Sizes["left"] != 0.3 {
		t.Fatalf("layout %+v", l)
	}
	w := float64(d.GetAllocatedWidth())
	if got := float64(d.top.GetPosition()) / w; got < 0.29 || got > 0.31 {
		t.Fatalf("left size %.3f, want 0.3", got)
	}
}

func TestDockTabMenuOffersMoves(t *testing.T) {
	d, _, _ := newTestDock(t, nil)
	d.OpenMenu("explorer")
	pumpFor(100 * time.Millisecond)
	if d.popover == nil {
		t.Fatal("no popover")
	}
	box := widgetsOf(d.popover)
	if len(box) == 0 {
		t.Fatal("empty popover")
	}
	inner := &gtk.Box{Container: gtk.Container{Widget: *box[0]}}
	var texts []string
	var rows []*gtk.Widget
	for _, w := range widgetsOf(inner) {
		v, err := w.GetProperty("text")
		if err == nil {
			texts = append(texts, v.(string))
			rows = append(rows, w)
		}
	}
	want := []string{"Move to Left", "Move to Center", "Move to Right", "Move to Bottom"}
	for i := range want {
		if i >= len(texts) || texts[i] != want[i] {
			t.Fatalf("menu = %v", texts)
		}
	}
	if rows[0].GetSensitive() {
		t.Fatal("the zone the panel is in cannot be chosen")
	}
	rows[3].Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "the move", func() bool { return d.ZoneOf("explorer") == "bottom" })
}

func TestWindowDockWiringSavesTheLayoutAndPresentsResults(t *testing.T) {
	pw := newPanelWindow(t, nil)
	pw.startEmpty(t)
	d := pw.Dock()
	for _, id := range []string{"conversation", "results", "explorer", "details"} {
		if d.ZoneOf(id) == "" {
			t.Fatalf("panel %s is not docked", id)
		}
	}
	if got := int(pw.hdr.ZoneSlot.GetChildren().Length()); got != 4 {
		t.Fatalf("the header holds %d zone buttons, want 4", got)
	}
	pumpFor(1000 * time.Millisecond) // what the start reported is written first
	before := pw.saved.count()
	d.Move("results", "left")
	pumpUntil(t, "the layout to be saved", func() bool { return pw.saved.count() > before })
	pw.saved.saver.Flush(2 * time.Second)
	v, ok := pw.saved.saver.Latest()
	if !ok {
		t.Fatal("nothing saved")
	}
	norm := docklayout.Normalize(plainJSON(v), Panels)
	if got := norm.Zones["left"]; len(got) != 2 || got[1] != "results" {
		t.Fatalf("saved zones %v", norm.Zones)
	}
	// a window closed saves the final state once more, also what on_change missed
	before = pw.saved.count()
	pw.Close()
	pw.saved.saver.Flush(2 * time.Second)
	if pw.saved.count() <= before {
		t.Fatal("closing must save the final layout")
	}
}

func TestWindowRestoresTheSavedLayout(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": []any{"results"}, "center": []any{"explorer", "details"},
		"right": []any{}, "bottom": []any{"conversation"}}, "hidden": []any{"left"}}
	pw := newPanelWindow(t, saved)
	pw.startEmpty(t)
	d := pw.Dock()
	if d.ZoneOf("results") != "left" || d.ZoneOf("explorer") != "center" || d.ZoneVisible("left") {
		t.Fatalf("saved layout not restored: results %s explorer %s left shown %v", d.ZoneOf("results"), d.ZoneOf("explorer"), d.ZoneVisible("left"))
	}
}

// A handle the user moves (here: the pane has the keyboard focus, as with F8) records the new size and
// reports it once the handle rests; the other panes keep their sizes.
func TestDockRecordsAHandleTheUserMoves(t *testing.T) {
	d, changes, _ := newTestDock(t, nil)
	w := float64(d.GetAllocatedWidth())
	rightBefore := d.layout.Sizes["right"]
	d.top.GrabFocus()
	if !d.top.IsFocus() {
		t.Skip("the pane cannot take the focus here")
	}
	d.top.SetPosition(int(w * 0.4))
	pumpUntil(t, "the size to be reported", func() bool { return len(*changes) > 0 })
	got := (*changes)[len(*changes)-1].Sizes
	if got["left"] < 0.39 || got["left"] > 0.41 {
		t.Fatalf("left = %.3f, want 0.4", got["left"])
	}
	if got["right"] != rightBefore {
		t.Fatalf("right changed from %.3f to %.3f", rightBefore, got["right"])
	}
}

// Positions GTK or the dock set themselves (a resize, ApplySizes) are no change of the user's.
func TestDockResizeDoesNotReportSizes(t *testing.T) {
	d, changes, win := newTestDock(t, nil)
	win.Resize(1000, 700)
	pumpFor(300 * time.Millisecond)
	d.ApplySizes(1000, 700)
	pumpFor(450 * time.Millisecond)
	if len(*changes) != 0 {
		t.Fatalf("a resize reported %d changes", len(*changes))
	}
}
