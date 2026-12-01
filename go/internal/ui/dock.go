package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/docklayout"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// DockGroup is the tab group of the four notebooks: a tab can be dragged between zones.
const DockGroup = "chem-assistent-dock"

// Dock timings and sizes (dock.py).
const (
	DragSettleMS   = 150 // a handle drag is over this long after the last move with the button up
	DropTargetSize = 90  // px: room an empty zone gets while a tab is dragged over the window
)

// paneSizes: which layout size each pane's handle sets.
var paneSizes = map[string]string{"outer": "bottom", "top": "left", "inner": "right"}

// ZoneTitles and ZoneIcons (Adwaita symbolic icons).
var (
	ZoneTitles = map[string]string{"left": "Left", "center": "Center", "right": "Right", "bottom": "Bottom"}
	ZoneIcons  = map[string]string{"left": "sidebar-show-symbolic", "center": "view-dual-symbolic",
		"right": "sidebar-show-right-symbolic", "bottom": "go-bottom-symbolic"}
)

// dockPanel is one docked panel: its widget and the tab label shown in a zone.
type dockPanel struct {
	id     string
	title  string
	widget gtk.IWidget
	label  *gtk.EventBox
}

// Dock is dock.py's Dock: the four zones (left, center, right, bottom), each a Notebook, in nested panes:
// outer = top | bottom zone, top = left zone | inner, inner = center zone | right zone. All notebooks share
// one tab group, so a tab can be dragged into another zone; the tab's right click (or Menu key) popover
// offers "Move to …". A zone without a panel or hidden by the user is not shown; the panes give its room
// to the neighbours. docklayout does the bookkeeping (what a layout is, sizes <-> pane positions); the Dock
// mirrors it into widgets and reports every change as a layout through onChange (the window saves it).
// The widgets are the truth for the order of tabs and the shown tab, the Dock keeps the rest (hidden
// zones, sizes). Main thread only.
type Dock struct {
	*gtk.Box
	onChange func(docklayout.Layout)

	layout   docklayout.Layout
	panels   map[string]*dockPanel
	byWidget map[uintptr]string
	busy     int
	dragging bool
	dragPane string
	timer    glib.SourceHandle
	sized    bool
	size     [2]int
	applied  [2]int
	popover  *gtk.Popover

	zones   map[string]*gtk.Notebook
	outer   *gtk.Paned
	top     *gtk.Paned
	inner   *gtk.Paned
	panes   map[string]*gtk.Paned
	buttons map[string]*gtk.ToggleButton
}

// NewDock makes the dock for a normalized layout; onChange gets every change the user makes.
func NewDock(layout docklayout.Layout, onChange func(docklayout.Layout)) (*Dock, error) {
	box, err := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	if err != nil {
		return nil, err
	}
	d := &Dock{Box: box, onChange: onChange, layout: copyLayout(layout), panels: map[string]*dockPanel{},
		byWidget: map[uintptr]string{}, zones: map[string]*gtk.Notebook{}, buttons: map[string]*gtk.ToggleButton{}}
	for _, zone := range docklayout.Zones {
		zone := zone
		nb, _ := gtk.NotebookNew()
		nb.SetGroupName(DockGroup)
		nb.SetScrollable(true)
		nb.SetNoShowAll(true) // a window's ShowAll must not bring hidden or empty zones back
		// no create-window handler: a tab dropped outside any zone does nothing
		nb.Connect("page-added", func() { d.pagesChanged() })
		nb.Connect("page-removed", func() { d.pagesChanged() })
		nb.Connect("page-reordered", func() { d.pagesChanged() })
		nb.Connect("switch-page", func(_ *gtk.Notebook, page *gtk.Widget) { d.switched(page, zone) })
		nb.Connect("drag-begin", func() { d.dragBegin() })
		nb.ConnectAfter("drag-end", func() { d.dragEnd() })
		nb.Connect("popup-menu", func(nb *gtk.Notebook) bool { return d.menuKey(nb) })
		d.zones[zone] = nb
	}
	d.outer, _ = gtk.PanedNew(gtk.ORIENTATION_VERTICAL)
	d.top, _ = gtk.PanedNew(gtk.ORIENTATION_HORIZONTAL)
	d.inner, _ = gtk.PanedNew(gtk.ORIENTATION_HORIZONTAL)
	d.panes = map[string]*gtk.Paned{"outer": d.outer, "top": d.top, "inner": d.inner}
	for name, pane := range d.panes {
		name, pane := name, pane
		pane.SetWideHandle(true)
		pane.SetNoShowAll(true)
		pane.Connect("notify::position", func() { d.paneMoved(name, pane) })
	}
	d.outer.Pack1(d.top, true, true)
	d.outer.Pack2(d.zones["bottom"], false, true)
	d.top.Pack1(d.zones["left"], false, true)
	d.top.Pack2(d.inner, true, true)
	d.inner.Pack1(d.zones["center"], true, true)
	d.inner.Pack2(d.zones["right"], false, true)
	d.PackStart(d.outer, true, true, 0)

	for _, zone := range docklayout.Zones {
		zone := zone
		b, _ := gtk.ToggleButtonNew()
		img, _ := gtk.ImageNewFromIconName(ZoneIcons[zone], gtk.ICON_SIZE_MENU)
		b.SetImage(img)
		b.SetRelief(gtk.RELIEF_NONE)
		b.Connect("toggled", func() { d.buttonToggled(b, zone) })
		d.buttons[zone] = b
	}
	d.settle(false)
	return d, nil
}

func copyLayout(l docklayout.Layout) docklayout.Layout {
	out := docklayout.Layout{Zones: map[string][]string{}, Current: map[string]string{}, Hidden: append([]string{}, l.Hidden...),
		Sizes: docklayout.Sizes{}}
	for _, zone := range docklayout.Zones {
		out.Zones[zone] = append([]string{}, l.Zones[zone]...)
	}
	for zone, id := range l.Current {
		out.Current[zone] = id
	}
	for k, v := range l.Sizes {
		out.Sizes[k] = v
	}
	if out.Hidden == nil {
		out.Hidden = []string{}
	}
	return out
}

// --- public API -----------------------------------------------------------------------------------

// AddPanel adds a panel in the zone (and at the place) the layout gives it. An id the layout does not
// know goes to the end of the center zone.
func (d *Dock) AddPanel(id, title, iconName, tooltip string, widget gtk.IWidget) {
	label := newPanelLabel(title, iconName, tooltip)
	panel := &dockPanel{id: id, title: title, widget: widget, label: label}
	label.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
		if gdk.EventButtonNewFromEvent(ev).Button() == 3 {
			d.openMenu(id)
			return true
		}
		return false
	})
	d.panels[id] = panel
	d.byWidget[widget.ToWidget().Native()] = id
	zone := d.zoneInLayout(id)
	if zone == "" {
		zone = "center"
		d.layout.Zones[zone] = append(d.layout.Zones[zone], id)
	}
	index := d.insertIndex(zone, id)
	widget.ToWidget().Show()
	d.quiet(func() {
		d.zones[zone].InsertPage(widget, label, index)
		d.preparePage(zone, widget)
		if d.layout.Current[zone] == id {
			d.zones[zone].SetCurrentPage(d.zones[zone].PageNum(widget))
		}
	})
	d.settle(false)
}

func newPanelLabel(title, iconName, tooltip string) *gtk.EventBox {
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	box.PackStart(icon(iconName), false, false, 0)
	box.PackStart(newLabel(title, "", false, false), false, false, 0)
	eb, _ := gtk.EventBoxNew()
	eb.SetVisibleWindow(false) // an event box: right click on the tab
	eb.Add(box)
	if tooltip != "" {
		eb.SetTooltipText(tooltip)
	}
	eb.ShowAll()
	return eb
}

// Move puts the panel at the end of zone, shows the zone and the panel.
func (d *Dock) Move(id, zone string) {
	panel := d.panels[id]
	nb := d.zones[zone]
	if panel == nil || nb == nil {
		return
	}
	source := d.zoneOf(id)
	d.quiet(func() {
		if source != zone {
			if source != "" {
				// Removing a page releases its child and tab label: hold them over the move (GTK's
				// detach_tab does the same).
				panel.widget.ToWidget().Ref()
				panel.label.Ref()
				d.zones[source].RemovePage(d.zones[source].PageNum(panel.widget))
				nb.AppendPage(panel.widget, panel.label)
				panel.widget.ToWidget().Unref()
				panel.label.Unref()
			} else {
				nb.AppendPage(panel.widget, panel.label)
			}
			d.preparePage(zone, panel.widget)
		}
		nb.SetCurrentPage(nb.PageNum(panel.widget))
		d.layout.Hidden = dockWithout(d.layout.Hidden, zone)
	})
	d.settle(true)
}

// Present switches the panel's zone to it and shows the zone (reported only if that changed something).
func (d *Dock) Present(id string) {
	panel := d.panels[id]
	zone := d.zoneOf(id)
	if panel == nil || zone == "" {
		return
	}
	if !dockHas(d.layout.Hidden, zone) && d.readCurrent()[zone] == id {
		return
	}
	d.quiet(func() {
		d.zones[zone].SetCurrentPage(d.zones[zone].PageNum(panel.widget))
		d.layout.Hidden = dockWithout(d.layout.Hidden, zone)
	})
	d.settle(true)
}

// SetZoneVisible hides or shows a zone; false when refused (the last visible zone stays).
func (d *Dock) SetZoneVisible(zone string, visible bool) bool {
	if d.zones[zone] == nil {
		return false
	}
	hidden := dockWithout(d.layout.Hidden, zone)
	if !visible {
		if !d.shown(zone, d.layout.Hidden) {
			hidden = append(hidden, zone) // an empty zone: only remember the choice
		} else {
			others := false
			for _, z := range docklayout.Zones {
				if z != zone && d.shown(z, hidden) {
					others = true
				}
			}
			if !others {
				d.syncButtons()
				return false
			}
			hidden = append(hidden, zone)
		}
	}
	var ordered []string
	for _, z := range docklayout.Zones {
		if dockHas(hidden, z) {
			ordered = append(ordered, z)
		}
	}
	if ordered == nil {
		ordered = []string{}
	}
	changed := !dockEqual(ordered, d.layout.Hidden)
	d.layout.Hidden = ordered
	d.settle(changed)
	return true
}

// ZoneVisible reports whether the zone is on screen.
func (d *Dock) ZoneVisible(zone string) bool { return d.shown(zone, d.layout.Hidden) }

// ToggleButtons are the four zone buttons (left, center, right, bottom) for the header.
func (d *Dock) ToggleButtons() []*gtk.ToggleButton {
	out := make([]*gtk.ToggleButton, 0, 4)
	for _, zone := range docklayout.Zones {
		out = append(out, d.buttons[zone])
	}
	return out
}

// ZoneOf is the zone a panel is in ("" if unknown).
func (d *Dock) ZoneOf(id string) string { return d.zoneOf(id) }

// Layout is the current layout (a copy): tabs from the widgets, the rest as recorded.
func (d *Dock) Layout() docklayout.Layout {
	result := copyLayout(d.layout)
	zones := d.readZones()
	for _, zone := range docklayout.Zones { // panels not added yet keep their place
		result.Zones[zone] = d.mergeZone(d.layout.Zones[zone], zones[zone])
	}
	result.Current = d.mergedCurrent()
	return result
}

// ApplySizes sets the pane positions from the layout's sizes (after the window grew).
func (d *Dock) ApplySizes(width, height int) {
	d.size, d.sized = [2]int{width, height}, true
	d.applyPositions()
	// GTK clamps a position to the pane's allocation at that moment (the inner panes are not laid out
	// yet right after a resize) and keeps the clamped value: set it again once the layout has settled.
	for _, delay := range []uint{60, 300} {
		glib.TimeoutAdd(delay, func() bool {
			if !d.dragging && d.dragPane == "" {
				d.applyPositions()
			}
			return false
		})
	}
}

// ShowAll shows the panels; the zones decide their own visibility (a window ShowAll must not bring
// hidden zones back).
func (d *Dock) ShowAll() {
	d.Show()
	for _, p := range d.panels {
		p.widget.ToWidget().ShowAll()
		p.label.ShowAll()
	}
	d.settle(false)
}

// --- layout <-> widgets ---------------------------------------------------------------------------

func (d *Dock) quiet(f func()) {
	d.busy++
	defer func() { d.busy-- }()
	f()
}

func (d *Dock) insertIndex(zone, id string) int {
	order := d.layout.Zones[zone]
	present := d.readZones()[zone]
	pos := dockIndex(order, id)
	if pos < 0 {
		return -1
	}
	n := 0
	for _, other := range present {
		o := dockIndex(order, other)
		if o < 0 {
			return -1
		}
		if o < pos {
			n++
		}
	}
	return n
}

func (d *Dock) zoneInLayout(id string) string {
	for _, zone := range docklayout.Zones {
		if dockHas(d.layout.Zones[zone], id) {
			return zone
		}
	}
	return ""
}

func (d *Dock) zoneOf(id string) string {
	panel := d.panels[id]
	if panel == nil {
		return ""
	}
	for zone, nb := range d.zones {
		if nb.PageNum(panel.widget) >= 0 {
			return zone
		}
	}
	return ""
}

func (d *Dock) readZones() map[string][]string {
	result := map[string][]string{}
	for zone, nb := range d.zones {
		list := []string{}
		for i := 0; i < nb.GetNPages(); i++ {
			if page, err := nb.GetNthPage(i); err == nil && page != nil {
				if id, ok := d.byWidget[page.ToWidget().Native()]; ok {
					list = append(list, id)
				}
			}
		}
		result[zone] = list
	}
	return result
}

// mergeZone is a zone's ids: the tabs as the notebook holds them plus the ids of panels not added yet. While
// the notebook still agrees with the recorded order (the panels come one by one at startup), the recorded
// order stays: otherwise a saved order of two tabs would be lost when its first panel is added.
func (d *Dock) mergeZone(recorded, tabs []string) []string {
	var recordedAdded []string
	for _, id := range recorded {
		if d.panels[id] != nil {
			recordedAdded = append(recordedAdded, id)
		}
	}
	if dockEqual(recordedAdded, tabs) {
		return append([]string{}, recorded...)
	}
	out := append([]string{}, tabs...)
	for _, id := range recorded {
		if d.panels[id] == nil {
			out = append(out, id)
		}
	}
	return out
}

func (d *Dock) readCurrent() map[string]string {
	current := map[string]string{}
	for zone, nb := range d.zones {
		if page, err := nb.GetNthPage(nb.GetCurrentPage()); err == nil && page != nil {
			if id, ok := d.byWidget[page.ToWidget().Native()]; ok {
				current[zone] = id
			}
		}
	}
	return current
}

func (d *Dock) preparePage(zone string, widget gtk.IWidget) {
	nb := d.zones[zone]
	nb.SetTabReorderable(widget, true)
	nb.SetTabDetachable(widget, true)
}

// shown: should the zone be on screen: not hidden and a panel in it (or room for a drop).
func (d *Dock) shown(zone string, hidden []string) bool {
	if dockHas(hidden, zone) {
		return false
	}
	return d.zones[zone].GetNPages() > 0 || d.dragging
}

// settle mirrors the layout state into widgets (visibility, buttons, positions).
func (d *Dock) settle(emit bool) {
	if d.busy > 0 || d.dragging {
		return
	}
	zones := d.readZones()
	for _, zone := range docklayout.Zones {
		d.layout.Zones[zone] = d.mergeZone(d.layout.Zones[zone], zones[zone])
	}
	d.layout.Current = d.mergedCurrent()
	anyShown, anyPage := false, false
	for _, z := range docklayout.Zones {
		if d.zones[z].GetNPages() > 0 {
			anyPage = true
			if !dockHas(d.layout.Hidden, z) {
				anyShown = true
			}
		}
	}
	if !anyShown && anyPage {
		d.layout.Hidden = []string{} // never an invisible window
	}
	d.updateVisibility()
	d.syncButtons()
	d.applyPositions()
	if emit {
		d.emit()
	}
}

// mergedCurrent is the shown tab per zone; a zone whose saved tab is not added yet keeps it.
func (d *Dock) mergedCurrent() map[string]string {
	current := d.readCurrent()
	for zone, id := range d.layout.Current {
		if d.panels[id] == nil {
			current[zone] = id
		}
	}
	return current
}

func (d *Dock) updateVisibility() {
	shown := map[string]bool{}
	for _, zone := range docklayout.Zones {
		shown[zone] = d.shown(zone, d.layout.Hidden)
	}
	for zone, nb := range d.zones {
		if d.dragging && nb.GetNPages() == 0 {
			nb.SetSizeRequest(DropTargetSize, DropTargetSize)
		} else {
			nb.SetSizeRequest(-1, -1)
		}
		nb.SetVisible(shown[zone])
	}
	d.inner.SetVisible(shown["center"] || shown["right"])
	d.top.SetVisible(shown["left"] || d.inner.GetVisible())
	d.outer.SetVisible(d.top.GetVisible() || shown["bottom"])
}

func (d *Dock) syncButtons() {
	var shownZones []string
	for _, zone := range docklayout.Zones {
		if d.shown(zone, d.layout.Hidden) && d.zones[zone].GetNPages() > 0 {
			shownZones = append(shownZones, zone)
		}
	}
	d.quiet(func() {
		for zone, b := range d.buttons {
			empty := d.zones[zone].GetNPages() == 0
			b.SetActive(!empty && !dockHas(d.layout.Hidden, zone))
			last := len(shownZones) == 1 && shownZones[0] == zone
			b.SetSensitive(!empty && !last)
			name := dockLower(ZoneTitles[zone])
			switch {
			case empty:
				b.SetTooltipText("Empty: drag a panel here")
			case last:
				b.SetTooltipText("The " + name + " container is the last one visible")
			default:
				b.SetTooltipText("Show/hide the " + name + " container")
			}
		}
	})
}

func (d *Dock) buttonToggled(b *gtk.ToggleButton, zone string) {
	if d.busy > 0 {
		return
	}
	if !d.SetZoneVisible(zone, b.GetActive()) {
		d.syncButtons()
	}
}

func (d *Dock) emit() {
	if d.busy == 0 && d.onChange != nil {
		d.onChange(d.Layout())
	}
}

// --- sizes ------------------------------------------------------------------------------------------

func (d *Dock) dockSize() (int, int) {
	w, h := d.GetAllocatedWidth(), d.GetAllocatedHeight()
	if w > 1 && h > 1 {
		return w, h
	}
	if d.sized {
		return d.size[0], d.size[1]
	}
	return 0, 0
}

func (d *Dock) shownMap() map[string]bool {
	m := map[string]bool{}
	for _, zone := range docklayout.Zones {
		m[zone] = d.shown(zone, d.layout.Hidden)
	}
	return m
}

func (d *Dock) applyPositions() {
	if !d.sized {
		return
	}
	w, h := d.dockSize()
	if w <= 0 || h <= 0 {
		return
	}
	pos := docklayout.PositionsFromFractions(d.layout.Sizes, float64(w), float64(h))
	if !d.shown("left", d.layout.Hidden) { // right is measured against the whole width
		pos.Inner += pos.Top
	}
	d.applied = [2]int{w, h}
	want := map[string]int{"outer": pos.Outer, "top": pos.Top, "inner": pos.Inner}
	d.quiet(func() {
		for name, pane := range d.panes {
			if pane.GetPosition() != want[name] {
				pane.SetPosition(want[name])
			}
		}
	})
}

// fractions are the sizes the live pane positions give.
func (d *Dock) fractions(w, h int) docklayout.Sizes {
	p := docklayout.Positions{Outer: d.outer.GetPosition(), Top: d.top.GetPosition(), Inner: d.inner.GetPosition()}
	if !d.shown("left", d.layout.Hidden) { // right is measured against the whole width
		p.Top = 0
	}
	return docklayout.FractionsFromPositions(p, float64(w), float64(h))
}

// buttonHeld reads button 1 from the pointer (GTK 3's pane gestures may swallow the button events).
func (d *Dock) buttonHeld() bool {
	gw, err := d.GetWindow()
	if err != nil || gw == nil {
		return false
	}
	return gtkx.Button1Held(gw)
}

func (d *Dock) userMoves(pane *gtk.Paned) bool { return pane.IsFocus() || d.buttonHeld() }

// paneMoved records the size the user drags a handle to: a position change counts only while button 1 is
// held (or the pane has the keyboard focus, F8), and only for the pane the drag began on; positions GTK
// sets itself (clamping during a resize) and our own are not the user's.
func (d *Dock) paneMoved(name string, pane *gtk.Paned) {
	if d.busy > 0 || d.dragging || !d.sized {
		return
	}
	if d.dragPane != "" && d.dragPane != name {
		return
	}
	if !d.userMoves(pane) {
		return
	}
	w, h := d.dockSize()
	key := paneSizes[name]
	if d.applied != [2]int{w, h} || !docklayout.MeasurableSizes(d.shownMap())[key] {
		return
	}
	d.dragPane = name
	d.layout.Sizes[key] = d.fractions(w, h)[key]
	if d.timer != 0 {
		glib.SourceRemove(d.timer)
	}
	d.timer = glib.TimeoutAdd(DragSettleMS, func() bool { return d.paneSettled() })
}

// paneSettled: the handle rests; set the other panes (right keeps its width) and report.
func (d *Dock) paneSettled() bool {
	if d.buttonHeld() {
		return true // still held: ask again
	}
	d.timer = 0
	d.dragPane = ""
	d.applyPositions()
	d.emit()
	return false
}

// --- tab signals ----------------------------------------------------------------------------------

func (d *Dock) pagesChanged() {
	if d.busy > 0 || d.dragging {
		return // a drag settles on drag-end
	}
	glib.IdleAdd(func() bool { d.settle(true); return false })
}

func (d *Dock) switched(page *gtk.Widget, zone string) {
	if d.busy > 0 || d.dragging || page == nil {
		return
	}
	// The notebook's current page is not updated yet inside this signal.
	id, ok := d.byWidget[page.Native()]
	if ok && d.layout.Current[zone] != id {
		d.layout.Current[zone] = id
		layout := d.Layout()
		layout.Current[zone] = id
		if d.onChange != nil {
			d.onChange(layout)
		}
	}
}

func (d *Dock) dragBegin() {
	d.dragging = true
	d.updateVisibility() // empty zones become drop targets
	d.applyPositions()
}

func (d *Dock) dragEnd() {
	// The drop's page-added/-removed have run; settle when the drag is over.
	glib.IdleAdd(func() bool {
		d.dragging = false
		d.settle(true)
		return false
	})
}

// --- tab menu ---------------------------------------------------------------------------------------

func (d *Dock) menuKey(nb *gtk.Notebook) bool {
	if page, err := nb.GetNthPage(nb.GetCurrentPage()); err == nil && page != nil {
		if id, ok := d.byWidget[page.ToWidget().Native()]; ok {
			d.openMenu(id)
		}
	}
	return true
}

// OpenMenu opens a tab's "Move to …" popover (right click; tests).
func (d *Dock) OpenMenu(id string) { d.openMenu(id) }

func (d *Dock) openMenu(id string) {
	panel := d.panels[id]
	if panel == nil {
		return
	}
	current := d.zoneOf(id)
	pop, _ := gtk.PopoverNew(panel.label)
	box := newBox(gtk.ORIENTATION_VERTICAL, 0)
	box.SetMarginTop(6)
	box.SetMarginBottom(6)
	box.SetMarginStart(6)
	box.SetMarginEnd(6)
	for _, zone := range docklayout.Zones {
		zone := zone
		item, _ := gtk.ModelButtonNew()
		_ = item.SetProperty("text", "Move to "+ZoneTitles[zone])
		item.SetSensitive(zone != current)
		item.Connect("clicked", func() {
			pop.Popdown()
			glib.IdleAdd(func() bool { d.Move(id, zone); return false }) // idle: may rebuild widgets
		})
		box.PackStart(item, false, false, 0)
	}
	box.ShowAll()
	pop.Add(box)
	d.popover = pop
	pop.Popup()
}

// --- small helpers ----------------------------------------------------------------------------------

func dockHas(list []string, v string) bool { return dockIndex(list, v) >= 0 }

func dockIndex(list []string, v string) int {
	for i, s := range list {
		if s == v {
			return i
		}
	}
	return -1
}

func dockWithout(list []string, v string) []string {
	out := []string{}
	for _, s := range list {
		if s != v {
			out = append(out, s)
		}
	}
	return out
}

func dockEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func dockLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// gotk3 runs the finalizers of its Go wrappers (unref, free) on the garbage collector's goroutine, a thread
// GTK is not safe on: with many widgets coming and going (the Details panel rebuilds its content on every
// selection) that corrupted GTK's state now and then (css value assertions, double unrefs). The finalizers
// are handed to the main loop instead (g_idle_add is thread safe).
func init() {
	glib.FinalizerStrategy = func(f glib.Finalizer) {
		glib.IdleAdd(func() bool { f(); return false })
	}
}
