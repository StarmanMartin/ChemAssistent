package ui

import (
	"context"
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// TreeStore columns (explorer_view.py: ICON, TEXT, TOOLTIP, KIND, DATA; DATA is an index into rows).
const (
	colIcon = iota
	colText
	colTooltip
	colKind
	colRef
)

// ExplorerOptions connect the panel with the window (explorer_view.ExplorerPanel's arguments).
type ExplorerOptions struct {
	// OpenURL opens an element's link, OpenSettings the settings ("Chemotion is not set up").
	OpenURL      func(url string)
	OpenSettings func()
	// Mention puts a text into the chat input (nil: no "Mention in message" entry).
	Mention func(text string)
	// OnSelect gets the selection when it changes.
	OnSelect func(items []uilogic.Item)
	// Source is the ELN (*eln.Source).
	Source uilogic.Source
	// Install installs the chemotionapi release the error text suggests ("Change to …"); nil: no such button
	// (Windows, tests). It runs in its own goroutine and reports whether it worked and a text.
	Install func(release string) (ok bool, text string)
	// Deliver brings a function to the main loop (default: glib.IdleAdd).
	Deliver uilogic.Deliver
}

// rowData is what a tree row stands for.
type rowData struct {
	kind   string
	node   *eln.Node       // collection, group
	elem   eln.Row         // element
	anchor *uilogic.Anchor // anchor
	parent *eln.Node       // element: its collection
}

type openedCollection struct {
	ref       *gtk.TreeRowReference
	requested map[string]bool
}

// ExplorerPanel is the Explorer: the Chemotion ELN as a file explorer. Collections are folders, elements
// the files; the tree is loaded when the tab is first shown, a collection's elements when it is opened
// (per type the first PerPage, then a "More…" row). All requests go through one worker; its answers come
// back on the main loop. Rows of one collection: its subcollections, then per type (in the order of the
// types) its elements; every type of an opened collection has one anchor row (Loading… / More… / error)
// that new rows are inserted before. Main thread only.
type ExplorerPanel struct {
	*gtk.Box
	opts   ExplorerOptions
	worker *uilogic.Worker

	types   []eln.TypeInfo
	enabled []string
	rows    map[int]*rowData
	nextRef int

	opened         map[eln.CollectionKey]*openedCollection
	restoreExpand  map[any]bool // eln.CollectionKey or "shared"
	restorePages   map[restoreKey]int
	typesChanged   bool
	checks         map[string]*gtk.CheckButton
	started        bool
	closed         bool
	release        string
	installing     bool
	loadingChecks  bool
	selectionCount int

	status      *gtk.Label
	typesButton *gtk.MenuButton
	typesLabel  *gtk.Label
	problem     *gtk.Box
	problemText *gtk.Label
	settingsBtn *gtk.Button
	changeBtn   *gtk.Button
	store       *gtk.TreeStore
	filter      *gtk.TreeModelFilter
	view        *gtk.TreeView
}

type restoreKey struct {
	key eln.CollectionKey
	typ string
}

// NewExplorerPanel builds the panel; nothing is fetched before it is shown the first time.
func NewExplorerPanel(opts ExplorerOptions) (*ExplorerPanel, error) {
	box, err := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	if err != nil {
		return nil, err
	}
	if opts.Deliver == nil {
		opts.Deliver = func(f func()) { glib.IdleAdd(func() bool { f(); return false }) }
	}
	p := &ExplorerPanel{Box: box, opts: opts, rows: map[int]*rowData{}, opened: map[eln.CollectionKey]*openedCollection{},
		restoreExpand: map[any]bool{}, restorePages: map[restoreKey]int{}, checks: map[string]*gtk.CheckButton{}}
	p.worker = uilogic.NewWorker(opts.Deliver)

	toolbar := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	toolbar.SetBorderWidth(6)
	p.status = newLabel("", "dim", false, false)
	p.status.SetEllipsize(pango.ELLIPSIZE_END)
	toolbar.PackStart(p.status, true, true, 0)
	p.typesButton, _ = gtk.MenuButtonNew()
	p.typesButton.SetRelief(gtk.RELIEF_NONE)
	p.typesButton.SetTooltipText("Choose the element types to show")
	p.typesLabel = newLabel("Types", "", false, false)
	content := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	content.PackStart(p.typesLabel, false, false, 0)
	arrow, _ := gtk.ImageNewFromIconName("pan-down-symbolic", gtk.ICON_SIZE_BUTTON)
	content.PackStart(arrow, false, false, 0)
	p.typesButton.Add(content)
	p.typesButton.SetSensitive(false) // until the types are known
	toolbar.PackEnd(p.typesButton, false, false, 0)
	toolbar.PackEnd(iconButton("view-refresh-symbolic", "Load the collections again", p.Refresh), false, false, 0)
	p.PackStart(toolbar, false, false, 0)

	// Shown instead of the tree while it cannot be loaded.
	p.problem = newBox(gtk.ORIENTATION_VERTICAL, 8)
	p.problem.SetBorderWidth(12)
	p.problemText = newLabel("", "", true, true)
	p.problem.PackStart(p.problemText, false, false, 0)
	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	retry, _ := gtk.ButtonNewWithLabel("Try again")
	retry.Connect("clicked", func() { p.Refresh() })
	buttons.PackStart(retry, false, false, 0)
	p.settingsBtn, _ = gtk.ButtonNewWithLabel("Open settings…")
	p.settingsBtn.Connect("clicked", func() {
		if p.opts.OpenSettings != nil {
			p.opts.OpenSettings()
		}
	})
	p.settingsBtn.SetNoShowAll(true)
	buttons.PackStart(p.settingsBtn, false, false, 0)
	p.changeBtn, _ = gtk.ButtonNew()
	p.changeBtn.Connect("clicked", func() { p.changeRelease() })
	p.changeBtn.SetNoShowAll(true)
	buttons.PackStart(p.changeBtn, false, false, 0)
	p.problem.PackStart(buttons, false, false, 0)
	p.problem.SetNoShowAll(true)
	p.PackStart(p.problem, false, false, 0)

	p.store, _ = gtk.TreeStoreNew(glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_INT)
	p.filter, _ = p.store.FilterNew(nil)
	p.filter.SetVisibleFunc(p.visible)
	p.view, _ = gtk.TreeViewNewWithModel(p.filter)
	p.view.SetHeadersVisible(false)
	p.view.SetEnableSearch(true)
	p.view.SetSearchColumn(colText)
	p.view.SetSearchEqualFunc(p.searchEqual)
	p.view.SetTooltipColumn(colTooltip)
	column, _ := gtk.TreeViewColumnNew()
	iconCell, _ := gtk.CellRendererPixbufNew()
	column.PackStart(iconCell, false)
	column.AddAttribute(iconCell, "icon-name", colIcon)
	textCell, _ := gtk.CellRendererTextNew()
	_ = textCell.SetProperty("ellipsize", pango.ELLIPSIZE_END)
	column.PackStart(textCell, true)
	column.AddAttribute(textCell, "markup", colText)
	p.view.AppendColumn(column)
	p.view.Connect("row-expanded", func(_ *gtk.TreeView, iter *gtk.TreeIter) { p.onExpanded(iter) })
	p.view.Connect("row-activated", func(_ *gtk.TreeView, path *gtk.TreePath) { p.onActivated(path) })
	p.view.Connect("button-release-event", func(_ *gtk.TreeView, ev *gdk.Event) bool { return p.onClick(ev) })
	p.view.Connect("button-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool { return p.onPress(ev) })
	selection, _ := p.view.GetSelection()
	selection.SetMode(gtk.SELECTION_MULTIPLE)
	selection.SetSelectFunction(p.selectable)
	selection.Connect("changed", func() { p.selectionChanged() })
	p.view.Connect("popup-menu", func() bool { return p.onPopupMenu() })
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.Add(p.view)
	p.PackStart(scroller, true, true, 0)

	// Nothing is fetched before the tab is shown the first time.
	p.Connect("map", func() { p.Start() })
	return p, nil
}

// Request is the worker's request: the Details panel shares it (one ELN request at a time).
func (p *ExplorerPanel) Request(work func(ctx context.Context) (any, error), done func(any), failed func(error)) {
	p.worker.Request(work, done, failed)
}

// Worker is the panel's request worker.
func (p *ExplorerPanel) Worker() *uilogic.Worker { return p.worker }

// Status is the status line's text (tests).
func (p *ExplorerPanel) Status() string { return p.status.GetLabel() }

// View is the tree view (tests).
func (p *ExplorerPanel) View() *gtk.TreeView { return p.view }

// Start loads the tree once.
func (p *ExplorerPanel) Start() {
	if p.started || p.closed {
		return
	}
	p.started = true
	p.Refresh()
}

// Refresh loads everything again: types, collections; the opened collections are opened again with as
// many pages per type as they showed.
func (p *ExplorerPanel) Refresh() {
	p.started = true
	p.remember()
	p.worker.Reset()
	p.store.Clear()
	p.rows = map[int]*rowData{}
	p.opened = map[eln.CollectionKey]*openedCollection{}
	p.showProblem("", "")
	p.status.SetText("Loading the collections…")
	src := p.opts.Source
	p.worker.Request(func(ctx context.Context) (any, error) { return src.Types(ctx) },
		func(v any) { p.gotTypes(v.([]eln.TypeInfo)) }, p.failed)
}

func (p *ExplorerPanel) gotTypes(types []eln.TypeInfo) {
	p.types = types
	p.enabled = nil
	for _, t := range types {
		if t.Shown {
			p.enabled = append(p.enabled, t.Name)
		}
	}
	p.buildTypesPopover()
	p.filter.Refilter()
	src := p.opts.Source
	p.worker.Request(func(ctx context.Context) (any, error) { return src.Collections(ctx) },
		func(v any) { p.gotCollections(v.([]*eln.Node)) }, p.failed)
}

// --- the types dropdown ------------------------------------------------------------------------------

func (p *ExplorerPanel) buildTypesPopover() {
	box := newBox(gtk.ORIENTATION_VERTICAL, 2)
	box.SetBorderWidth(8)
	genericHeading := false
	p.checks = map[string]*gtk.CheckButton{}
	p.loadingChecks = true
	for _, t := range p.types {
		if t.Generic && !genericHeading {
			genericHeading = true
			sep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
			sep.SetMarginTop(4)
			sep.SetMarginBottom(4)
			box.PackStart(sep, false, false, 0)
			box.PackStart(newLabel("Generic elements", "dim", false, false), false, false, 0)
		}
		check, _ := gtk.CheckButtonNewWithLabel(t.Label)
		check.SetActive(dockHas(p.enabled, t.Name))
		name := t.Name
		check.Connect("toggled", func() {
			if !p.loadingChecks {
				p.SetShown(name, check.GetActive())
			}
		})
		p.checks[t.Name] = check
		box.PackStart(check, false, false, 0)
	}
	p.loadingChecks = false
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.SetPropagateNaturalHeight(true)
	scroller.SetMaxContentHeight(420)
	scroller.Add(box)
	scroller.ShowAll()
	pop, _ := gtk.PopoverNew(p.typesButton)
	pop.Add(scroller)
	pop.Connect("closed", func() { p.saveTypes() })
	p.typesButton.SetPopover(pop)
	p.typesButton.SetSensitive(true)
	p.updateTypesLabel()
}

func (p *ExplorerPanel) updateTypesLabel() {
	p.typesLabel.SetText(uilogic.TypesLabel(len(p.enabled), len(p.types)))
}

// SetShown shows or hides one type; a type turned on is loaded in every opened collection that has not
// requested it yet.
func (p *ExplorerPanel) SetShown(name string, shown bool) {
	if shown == dockHas(p.enabled, name) {
		return
	}
	p.enabled = uilogic.EnabledOrder(p.types, p.enabled, name, shown)
	p.typesChanged = true
	if check := p.checks[name]; check != nil && check.GetActive() != shown {
		p.loadingChecks = true
		check.SetActive(shown)
		p.loadingChecks = false
	}
	p.updateTypesLabel()
	p.filter.Refilter()
	if shown {
		for _, oc := range p.opened {
			if row := p.rowOfRef(oc.ref); row != nil && !oc.requested[name] {
				p.addType(row, name, oc.requested)
			}
		}
	}
}

// saveTypes saves the choice when the popover closes, in its own goroutine, not the worker's: saving may
// wait for the keyring (an unlock prompt), and the pages queued behind it would wait too.
func (p *ExplorerPanel) saveTypes() {
	if !p.typesChanged {
		return
	}
	p.typesChanged = false
	shown := append([]string{}, p.enabled...)
	known := make([]string, len(p.types))
	for i, t := range p.types {
		known[i] = t.Name
	}
	src := p.opts.Source
	go func() {
		if err := src.SaveTypes(shown, known); err != nil {
			text, _ := uilogic.ErrorText(err)
			p.opts.Deliver(func() { p.status.SetText(text) })
		}
	}()
}

func (p *ExplorerPanel) visible(model *gtk.TreeModel, iter *gtk.TreeIter) bool {
	kind := p.kindOf(model, iter)
	if kind == uilogic.KindElement || kind == uilogic.KindAnchor {
		if d := p.dataOf(model, iter); d != nil {
			return dockHas(p.enabled, d.typeName())
		}
	}
	return true
}

func (d *rowData) typeName() string {
	if d.kind == uilogic.KindAnchor {
		return d.anchor.Type
	}
	return d.elem.Type
}

func (p *ExplorerPanel) gotCollections(nodes []*eln.Node) {
	p.store.Clear()
	p.rows = map[int]*rowData{}
	for _, node := range nodes {
		p.addCollection(nil, node)
	}
	p.status.SetText("Open a collection to see its elements.")
	p.restore()
}

// --- store helpers -----------------------------------------------------------------------------------

func (p *ExplorerPanel) newRef(d *rowData) int {
	p.nextRef++
	p.rows[p.nextRef] = d
	return p.nextRef
}

func (p *ExplorerPanel) setRow(iter *gtk.TreeIter, iconName, text, tooltip, kind string, d *rowData) {
	_ = p.store.SetValue(iter, colIcon, iconName)
	_ = p.store.SetValue(iter, colText, text)
	if tooltip != "" {
		_ = p.store.SetValue(iter, colTooltip, tooltip)
	}
	_ = p.store.SetValue(iter, colKind, kind)
	ref := 0
	if d != nil {
		ref = p.newRef(d)
	}
	_ = p.store.SetValue(iter, colRef, ref)
}

func (p *ExplorerPanel) appendRow(parent *gtk.TreeIter, iconName, text, tooltip, kind string, d *rowData) *gtk.TreeIter {
	iter := p.store.Append(parent)
	p.setRow(iter, iconName, text, tooltip, kind, d)
	return iter
}

func (p *ExplorerPanel) insertRowBefore(parent, sibling *gtk.TreeIter, iconName, text, tooltip, kind string, d *rowData) *gtk.TreeIter {
	iter := p.store.InsertBefore(parent, sibling)
	p.setRow(iter, iconName, text, tooltip, kind, d)
	return iter
}

func (p *ExplorerPanel) str(model *gtk.TreeModel, iter *gtk.TreeIter, col int) string {
	v, err := model.GetValue(iter, col)
	if err != nil {
		return ""
	}
	s, _ := v.GetString()
	return s
}

func (p *ExplorerPanel) kindOf(model *gtk.TreeModel, iter *gtk.TreeIter) string {
	return p.str(model, iter, colKind)
}

func (p *ExplorerPanel) dataOf(model *gtk.TreeModel, iter *gtk.TreeIter) *rowData {
	v, err := model.GetValue(iter, colRef)
	if err != nil {
		return nil
	}
	i, err := v.GoValue()
	if err != nil {
		return nil
	}
	n, _ := i.(int)
	return p.rows[n]
}

func (p *ExplorerPanel) sKind(iter *gtk.TreeIter) string { return p.kindOf(&p.store.TreeModel, iter) }
func (p *ExplorerPanel) sData(iter *gtk.TreeIter) *rowData {
	return p.dataOf(&p.store.TreeModel, iter)
}
func (p *ExplorerPanel) sIcon(iter *gtk.TreeIter) string {
	return p.str(&p.store.TreeModel, iter, colIcon)
}

func (p *ExplorerPanel) children(parent *gtk.TreeIter) []*gtk.TreeIter {
	var out []*gtk.TreeIter
	child := &gtk.TreeIter{}
	if !p.store.IterChildren(parent, child) {
		return nil
	}
	for {
		c := *child
		out = append(out, &c)
		if !p.store.IterNext(child) {
			return out
		}
	}
}

func (p *ExplorerPanel) parentOf(iter *gtk.TreeIter) *gtk.TreeIter {
	parent := &gtk.TreeIter{}
	if p.store.IterParent(parent, iter) {
		return parent
	}
	return nil
}

func (p *ExplorerPanel) reference(iter *gtk.TreeIter) *gtk.TreeRowReference {
	path, err := p.store.GetPath(iter)
	if err != nil {
		return nil
	}
	ref, err := gtk.TreeRowReferenceNew(&p.store.TreeModel, path)
	if err != nil {
		return nil
	}
	return ref
}

func (p *ExplorerPanel) rowOfRef(ref *gtk.TreeRowReference) *gtk.TreeIter {
	if ref == nil {
		return nil
	}
	path := ref.GetPath()
	if path == nil {
		return nil
	}
	iter, err := p.store.GetIter(path)
	if err != nil {
		return nil
	}
	return iter
}

// storeIterOfFilterPath converts a view (filter) path to the store's iter.
func (p *ExplorerPanel) storeIter(path *gtk.TreePath) *gtk.TreeIter {
	iter, err := p.filter.GetIter(path)
	if err != nil {
		return nil
	}
	return p.filter.ConvertIterToChildIter(iter)
}

func (p *ExplorerPanel) viewPath(iter *gtk.TreeIter) *gtk.TreePath {
	path, err := p.store.GetPath(iter)
	if err != nil {
		return nil
	}
	return p.filter.ConvertChildPathToPath(path)
}

// --- remembering what is open ---------------------------------------------------------------------------

func (p *ExplorerPanel) remember() {
	if p.store.IterNChildren(nil) == 0 {
		return // nothing loaded (yet): keep what an earlier refresh remembered
	}
	expanded := map[any]bool{}
	var walk func(parent *gtk.TreeIter)
	walk = func(parent *gtk.TreeIter) {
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
		for _, row := range kids {
			kind := p.sKind(row)
			if kind != uilogic.KindGroup && kind != uilogic.KindCollection {
				continue
			}
			if path := p.viewPath(row); path != nil && p.view.RowExpanded(path) {
				if kind == uilogic.KindGroup {
					expanded["shared"] = true
				} else {
					expanded[eln.KeyOf(p.sData(row).node)] = true
				}
			}
			walk(row)
		}
	}
	walk(nil)
	pages := map[restoreKey]int{}
	for key, oc := range p.opened {
		row := p.rowOfRef(oc.ref)
		if row == nil {
			continue
		}
		counts := map[string]int{}
		for _, child := range p.children(row) {
			if p.sKind(child) == uilogic.KindElement {
				counts[p.sData(child).elem.Type]++
			}
		}
		for typ, n := range counts {
			pages[restoreKey{key, typ}] = uilogic.PagesFor(n)
		}
	}
	p.restoreExpand, p.restorePages = expanded, pages
}

// restore expands what was expanded before Refresh (parents first: the store is walked top-down);
// gotPage loads the further pages.
func (p *ExplorerPanel) restore() {
	if len(p.restoreExpand) == 0 {
		return
	}
	expanded := p.restoreExpand
	p.restoreExpand = map[any]bool{}
	var walk func(parent *gtk.TreeIter)
	walk = func(parent *gtk.TreeIter) {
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
		for _, row := range kids {
			var key any
			switch p.sKind(row) {
			case uilogic.KindGroup:
				key = "shared"
			case uilogic.KindCollection:
				key = eln.KeyOf(p.sData(row).node)
			}
			if key != nil && expanded[key] {
				if path := p.viewPath(row); path != nil {
					p.view.ExpandRow(path, false)
				}
				walk(row)
			}
		}
	}
	walk(nil)
}

// --- failures ------------------------------------------------------------------------------------------

func (p *ExplorerPanel) failed(err error) {
	p.store.Clear()
	p.rows = map[int]*rowData{}
	p.status.SetText("")
	text, release := uilogic.ErrorText(err)
	p.showProblem(text, release)
}

func (p *ExplorerPanel) showProblem(message, release string) {
	if message == "" {
		p.problem.Hide()
		return
	}
	p.problemText.SetText(message)
	p.problem.GetChildren().Foreach(func(item any) { // ShowAll skips a no_show_all widget itself
		if w, ok := item.(*gtk.Widget); ok {
			w.ShowAll()
		}
	})
	p.settingsBtn.SetVisible(strings.Contains(message, "settings"))
	if p.opts.Install == nil {
		release = ""
	}
	p.release = release
	p.changeBtn.SetLabel("Change to " + release)
	p.changeBtn.SetSensitive(!p.installing)
	p.changeBtn.SetVisible(release != "")
	p.problem.Show()
}

// changeRelease installs the suggested chemotionapi release (a goroutine: it takes a minute), then loads
// the tree again.
func (p *ExplorerPanel) changeRelease() {
	release := p.release
	if p.installing || release == "" || p.opts.Install == nil {
		return
	}
	p.installing = true
	p.changeBtn.SetSensitive(false)
	p.status.SetText("Installing chemotionapi " + release + ", this takes a minute…")
	install := p.opts.Install
	go func() {
		var ok bool
		var text string
		func() {
			defer func() {
				if r := recover(); r != nil {
					ok, text = false, "Installing "+release+" failed"
				}
			}()
			ok, text = install(release)
		}()
		p.opts.Deliver(func() { p.installDone(ok, text) })
	}()
}

func (p *ExplorerPanel) installDone(ok bool, text string) {
	p.installing = false
	if p.closed {
		return
	}
	p.changeBtn.SetSensitive(true)
	p.status.SetText(text)
	if ok {
		p.Refresh()
		p.status.SetText(text)
	}
}

// --- the tree ----------------------------------------------------------------------------------------

func (p *ExplorerPanel) addCollection(parent *gtk.TreeIter, node *eln.Node) {
	var row *gtk.TreeIter
	if node.ID == nil { // "Shared with me"
		row = p.appendRow(parent, uilogic.SharedIcon, uilogic.MarkupEscape(node.Label), "Collections others share with you",
			uilogic.KindGroup, &rowData{kind: uilogic.KindGroup, node: node})
	} else {
		iconName := uilogic.FolderIcon
		if parent == nil && node.Label == "All" && len(node.Children) == 0 {
			iconName = uilogic.AllIcon
		}
		row = p.appendRow(parent, iconName, uilogic.MarkupEscape(node.Label), node.Path, uilogic.KindCollection,
			&rowData{kind: uilogic.KindCollection, node: node})
	}
	for _, child := range node.Children {
		p.addCollection(row, child)
	}
	if node.ID != nil {
		p.appendRow(row, "", "<i>Loading…</i>", "", uilogic.KindPending, nil)
	}
}

// --- elements --------------------------------------------------------------------------------------------

func (p *ExplorerPanel) onExpanded(viewRow *gtk.TreeIter) {
	row := p.filter.ConvertIterToChildIter(viewRow)
	if p.sKind(row) != uilogic.KindCollection {
		return
	}
	pending := p.childOfKind(row, uilogic.KindPending)
	if pending == nil {
		return // opened before
	}
	node := p.sData(row).node
	requested := map[string]bool{}
	p.opened[eln.KeyOf(node)] = &openedCollection{ref: p.reference(row), requested: requested}
	for _, name := range p.enabled {
		p.addType(row, name, requested)
	}
	if len(p.enabled) > 0 {
		p.store.Remove(pending) // after the anchors: a row without children would collapse
	} else {
		_ = p.store.SetValue(pending, colText, "<i>No element types chosen</i>")
		_ = p.store.SetValue(pending, colKind, uilogic.KindNote)
	}
}

// addType adds the anchor of a type in an opened collection, in the place of its type (before the rows of
// the types after it), and loads its first page.
func (p *ExplorerPanel) addType(collection *gtk.TreeIter, typeName string, requested map[string]bool) {
	requested[typeName] = true
	rank := uilogic.RowOrder(p.types, typeName)
	var before *gtk.TreeIter
	var noteRefs []*gtk.TreeRowReference
	for _, child := range p.children(collection) {
		kind := p.sKind(child)
		if kind == uilogic.KindNote { // "Empty", "No element types chosen"
			noteRefs = append(noteRefs, p.reference(child))
		} else if (kind == uilogic.KindElement || kind == uilogic.KindAnchor) && before == nil {
			if uilogic.RowOrder(p.types, p.sData(child).typeName()) > rank {
				before = child
			}
		}
	}
	data := &rowData{kind: uilogic.KindAnchor, anchor: &uilogic.Anchor{Collection: p.sData(collection).node, Type: typeName, Page: 1}}
	var anchor *gtk.TreeIter
	if before != nil {
		anchor = p.insertRowBefore(collection, before, "", "", "", uilogic.KindAnchor, data)
	} else {
		anchor = p.appendRow(collection, "", "", "", uilogic.KindAnchor, data)
	}
	ref := p.reference(anchor)
	for _, n := range noteRefs { // after the anchor: a row without children would collapse
		if row := p.rowOfRef(n); row != nil {
			p.store.Remove(row)
		}
	}
	p.loadPage(ref)
}

func (p *ExplorerPanel) childOfKind(row *gtk.TreeIter, kind string) *gtk.TreeIter {
	for _, child := range p.children(row) {
		if p.sKind(child) == kind {
			return child
		}
	}
	return nil
}

func (p *ExplorerPanel) setAnchor(row *gtk.TreeIter, state, text, tooltip string) {
	p.sData(row).anchor.State = state
	_ = p.store.SetValue(row, colIcon, uilogic.StateIcons[state])
	_ = p.store.SetValue(row, colText, text)
	_ = p.store.SetValue(row, colTooltip, tooltip)
}

func (p *ExplorerPanel) loadPage(ref *gtk.TreeRowReference) {
	row := p.rowOfRef(ref)
	if row == nil {
		return
	}
	anchor := *p.sData(row).anchor
	p.setAnchor(row, uilogic.StateLoading, uilogic.LoadingText(p.types, anchor.Type), "")
	src := p.opts.Source
	p.worker.Request(func(ctx context.Context) (any, error) {
		return src.Page(ctx, anchor.Collection.Ref(), anchor.Type, anchor.Page, eln.PerPage)
	}, func(v any) { p.gotPage(ref, v.(*eln.PageResult)) }, func(err error) { p.pageFailed(ref, err) })
}

func (p *ExplorerPanel) gotPage(ref *gtk.TreeRowReference, page *eln.PageResult) {
	row := p.rowOfRef(ref)
	if row == nil { // refreshed or removed meanwhile
		return
	}
	anchor := p.sData(row).anchor
	parent := p.parentOf(row)
	iconName := uilogic.TypeIcon(anchor.Type)
	collection := p.sData(parent).node
	for _, item := range page.Items {
		d := &rowData{kind: uilogic.KindElement, elem: item, parent: collection}
		p.insertRowBefore(parent, row, iconName, uilogic.ElementText(item), item.Tooltip, uilogic.KindElement, d)
	}
	loaded := uilogic.Loaded(page)
	key := restoreKey{eln.KeyOf(anchor.Collection), anchor.Type}
	if page.More {
		anchor.Page = page.Page + 1
		p.setAnchor(row, uilogic.StateMore, uilogic.MoreText(p.types, anchor.Type, loaded, page.Total), uilogic.MoreTooltip())
		if p.restorePages[key] >= anchor.Page { // Refresh: as many pages as before
			p.loadPage(ref)
		} else {
			delete(p.restorePages, key)
		}
		return
	}
	delete(p.restorePages, key)
	p.store.Remove(row)
	p.markEmpty(parent)
}

func (p *ExplorerPanel) pageFailed(ref *gtk.TreeRowReference, err error) {
	row := p.rowOfRef(ref)
	if row == nil {
		return
	}
	text, _ := uilogic.ErrorText(err)
	p.setAnchor(row, uilogic.StateError, uilogic.ErrorRowText(p.types, p.sData(row).anchor.Type), text)
}

// markEmpty adds "Empty" to an opened collection without subcollections or elements.
func (p *ExplorerPanel) markEmpty(collection *gtk.TreeIter) {
	if p.store.IterNChildren(collection) == 0 {
		p.appendRow(collection, "", "<i>Empty</i>", "", uilogic.KindNote, nil)
	}
}

// --- clicks -------------------------------------------------------------------------------------------

func (p *ExplorerPanel) activate(row *gtk.TreeIter) {
	d := p.sData(row)
	switch p.sKind(row) {
	case uilogic.KindElement:
		if p.opts.OpenURL != nil {
			p.opts.OpenURL(d.elem.URL)
		}
	case uilogic.KindAnchor:
		if d.anchor.State == uilogic.StateMore || d.anchor.State == uilogic.StateError {
			p.loadPage(p.reference(row))
		}
	case uilogic.KindCollection, uilogic.KindGroup:
		path := p.viewPath(row)
		if path == nil {
			return
		}
		if p.view.RowExpanded(path) {
			p.view.CollapseRow(path)
		} else {
			p.view.ExpandRow(path, false)
		}
	}
}

func (p *ExplorerPanel) onActivated(path *gtk.TreePath) {
	if row := p.storeIter(path); row != nil {
		p.activate(row)
	}
}

// onClick: a single click is enough for "More…" and "try again" (an element opens with a double click or
// Enter, like a file).
func (p *ExplorerPanel) onClick(ev *gdk.Event) bool {
	b := gdk.EventButtonNewFromEvent(ev)
	if b.Button() != 1 {
		return false
	}
	path, _, _, _, ok := p.view.GetPathAtPos(int(b.X()), int(b.Y()))
	if !ok || path == nil {
		return false
	}
	row := p.storeIter(path)
	if row == nil || p.sKind(row) != uilogic.KindAnchor {
		return false
	}
	if st := p.sData(row).anchor.State; st == uilogic.StateMore || st == uilogic.StateError {
		p.activate(row)
		return true
	}
	return false
}

// --- the context menu ---------------------------------------------------------------------------------

func (p *ExplorerPanel) onPress(ev *gdk.Event) bool {
	b := gdk.EventButtonNewFromEvent(ev)
	if b.Type() != gdk.EVENT_BUTTON_PRESS || b.Button() != 3 {
		return false
	}
	path, _, _, _, ok := p.view.GetPathAtPos(int(b.X()), int(b.Y()))
	if !ok || path == nil {
		return false
	}
	selection, _ := p.view.GetSelection()
	if !selection.PathIsSelected(path) { // keep a selection the click is in
		p.view.SetCursor(path, nil, false)
	}
	var wx, wy int
	p.view.ConvertBinWindowToWidgetCoords(int(b.X()), int(b.Y()), &wx, &wy)
	row := p.storeIter(path)
	if row == nil {
		return false
	}
	return p.menu(row, wx, wy)
}

// onPopupMenu is the Menu key or Shift+F10: the menu of the selected row.
func (p *ExplorerPanel) onPopupMenu() bool {
	selection, _ := p.view.GetSelection()
	_, viewRow, ok := selection.GetSelected()
	if !ok || viewRow == nil {
		return false
	}
	path, err := p.filter.GetPath(viewRow)
	if err != nil {
		return false
	}
	column := p.view.GetColumn(0)
	area := p.view.GetCellArea(path, column)
	var wx, wy int
	p.view.ConvertBinWindowToWidgetCoords(area.GetX()+24, area.GetY()+area.GetHeight(), &wx, &wy)
	return p.menu(p.storeIter(path), wx, wy)
}

// Describe is describe(): an element or collection row as a selection item; ok false for other rows.
func (p *ExplorerPanel) Describe(row *gtk.TreeIter) (uilogic.Item, bool) {
	d := p.sData(row)
	switch p.sKind(row) {
	case uilogic.KindElement:
		return uilogic.DescribeElement(d.elem, d.parent, uilogic.TypeLabel(p.types, d.elem.Type), p.sIcon(row)), true
	case uilogic.KindCollection:
		return uilogic.DescribeCollection(d.node, p.sIcon(row)), true
	}
	return uilogic.Item{}, false
}

func (p *ExplorerPanel) menu(row *gtk.TreeIter, x, y int) bool {
	item, ok := p.Describe(row)
	if !ok {
		return false
	}
	entries := uilogic.MenuEntries(item, p.opts.Mention != nil)
	if len(entries) == 0 {
		return false
	}
	pop, _ := gtk.PopoverNew(p.view)
	pop.SetPointingTo(*gdk.RectangleNew(x, y, 1, 1))
	pop.SetPosition(gtk.POS_BOTTOM)
	box := newBox(gtk.ORIENTATION_VERTICAL, 0)
	box.SetBorderWidth(6)
	for _, e := range entries {
		e := e
		btn, _ := gtk.ModelButtonNew()
		_ = btn.SetProperty("text", e.Label)
		btn.Connect("clicked", func() {
			pop.Popdown()
			glib.IdleAdd(func() bool { p.runMenu(e.Action, item); return false })
		})
		box.PackStart(btn, false, false, 0)
	}
	box.ShowAll()
	pop.Add(box)
	pop.Popup()
	return true
}

func (p *ExplorerPanel) runMenu(action string, item uilogic.Item) {
	switch action {
	case "open":
		if p.opts.OpenURL != nil {
			p.opts.OpenURL(item.URL)
		}
	case "copy":
		p.copy(item.URL)
	case "mention":
		if p.opts.Mention != nil {
			p.opts.Mention(item.Text)
		}
	}
}

// ClipboardText is where "Copy link" puts the link (replaceable in tests).
var setClipboardText = func(text string) {
	if cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD); err == nil {
		cb.SetText(text)
	}
}

func (p *ExplorerPanel) copy(url string) {
	setClipboardText(url)
	p.status.SetText("Link copied.")
}

// --- selection -----------------------------------------------------------------------------------------

// selectable: only elements and collections (a click on "More…" keeps the selection).
func (p *ExplorerPanel) selectable(_ *gtk.TreeSelection, model *gtk.TreeModel, path *gtk.TreePath, selected bool) bool {
	if selected {
		return true
	}
	iter, err := model.GetIter(path)
	if err != nil {
		return false
	}
	kind := p.kindOf(model, iter)
	return kind == uilogic.KindElement || kind == uilogic.KindCollection
}

// SelectionItems are the selected elements and collections, top to bottom. The visible (filter) rows are
// walked depth first and asked whether they are selected: gotk3's SelectedForEach trips Go's pointer
// checks (go test -race).
func (p *ExplorerPanel) SelectionItems() []uilogic.Item {
	selection, _ := p.view.GetSelection()
	if selection.CountSelectedRows() == 0 {
		return nil
	}
	var items []uilogic.Item
	var visit func(parent *gtk.TreeIter)
	visit = func(parent *gtk.TreeIter) {
		child := &gtk.TreeIter{}
		if !p.filter.IterChildren(parent, child) {
			return
		}
		for {
			c := *child
			if selection.IterIsSelected(&c) {
				if row := p.filter.ConvertIterToChildIter(&c); row != nil {
					if item, ok := p.Describe(row); ok {
						items = append(items, item)
					}
				}
			}
			visit(&c)
			if !p.filter.IterNext(child) {
				return
			}
		}
	}
	visit(nil)
	return items
}

func (p *ExplorerPanel) selectionChanged() {
	if p.opts.OnSelect != nil && !p.closed {
		p.opts.OnSelect(p.SelectionItems())
	}
}

func (p *ExplorerPanel) searchEqual(model *gtk.TreeModel, _ int, key string, iter *gtk.TreeIter) bool {
	switch p.kindOf(model, iter) {
	case uilogic.KindCollection, uilogic.KindGroup, uilogic.KindElement:
	default:
		return true
	}
	d := p.dataOf(model, iter)
	if d == nil {
		return true
	}
	var fields []string
	switch d.kind {
	case uilogic.KindElement:
		fields = []string{d.elem.ShortLabel, d.elem.Name}
	default:
		fields = []string{d.node.Label}
	}
	return !uilogic.SearchMatches(key, fields...) // GTK's convention: false = a match
}

// Close ends the panel's worker.
func (p *ExplorerPanel) Close() {
	p.closed = true
	p.worker.Close()
}
