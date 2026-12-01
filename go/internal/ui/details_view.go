package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/detailslogic"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// JupyterTarget is where "Download to JupyterLab" puts files: the conversation's exchange folder and the
// function that sends what is new in it to JupyterLab (its notes say what was skipped).
type JupyterTarget struct {
	Exchange string
	Sync     func() ([]string, error)
}

// DownloadTargets is app.py's download_targets(): Jupyter is nil without JupyterLab; Downloads is the folder
// of "Open".
type DownloadTargets struct {
	Jupyter   *JupyterTarget
	Downloads string
}

// DetailsOptions connect the panel with the window (details_view.DetailsPanel's arguments).
type DetailsOptions struct {
	OpenURL func(url string)
	Mention func(text string)
	// Request runs work on the Explorer's worker (nil: no detail views, short cards only).
	Request func(work func(ctx context.Context) (any, error), done func(any), failed func(error))
	// Source is the ELN (details, previews, downloads).
	Source uilogic.Source
	// Targets gives the download targets of the conversation (nil: "Open" and "Download to…" only, in a
	// folder of the temp dir).
	Targets func() DownloadTargets
	// Deliver brings a function to the main loop (default: glib.IdleAdd).
	Deliver uilogic.Deliver
}

type previewKey struct {
	kind string
	id   int64
}

// DetailsPanel shows the elements and collections selected in the Explorer: one selected element opens its
// detail view at once (cached by type, id and updated_at); several items (and collections) show short
// cards, an element card opens its detail view ("All selected" goes back). A table row with a target has a
// button that opens the target's detail view; the views left that way form a trail of back buttons.
// A selection change while loading drops the late answer (request counter). Main thread only.
type DetailsPanel struct {
	*gtk.Box
	opts     DetailsOptions
	nav      *uilogic.Nav
	previews map[previewKey]*eln.Image // nil value: none (cached too)
	content  *gtk.Box
	keep     map[*gtk.FileChooserNativeDialog]bool
}

// NewDetailsPanel builds the panel (showing the empty hint).
func NewDetailsPanel(opts DetailsOptions) (*DetailsPanel, error) {
	box, err := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
	if err != nil {
		return nil, err
	}
	if opts.Deliver == nil {
		opts.Deliver = func(f func()) { glib.IdleAdd(func() bool { f(); return false }) }
	}
	d := &DetailsPanel{Box: box, opts: opts, nav: uilogic.NewNav(), previews: map[previewKey]*eln.Image{},
		keep: map[*gtk.FileChooserNativeDialog]bool{}}
	d.content = newBox(gtk.ORIENTATION_VERTICAL, 10)
	d.content.SetBorderWidth(12)
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.Add(d.content)
	d.PackStart(scroller, true, true, 0)
	d.ShowItems(nil)
	return d, nil
}

// Content is the box the views are built in (tests).
func (d *DetailsPanel) Content() *gtk.Box { return d.content }

func (d *DetailsPanel) clear() {
	d.content.GetChildren().Foreach(func(item any) {
		if w, ok := item.(*gtk.Widget); ok {
			d.content.Remove(w)
		}
	})
}

func (d *DetailsPanel) add(w gtk.IWidget) { d.content.PackStart(w, false, false, 0) }

func markupLabel(markup string, selectable bool) *gtk.Label {
	l := newLabel("", "", true, selectable)
	l.SetMarkup(markup)
	return l
}

func boldLabel(text string, selectable bool) *gtk.Label {
	return markupLabel("<b>"+uilogic.MarkupEscape(text)+"</b>", selectable)
}

func validMarkup(markup string) bool {
	return gtkx.ValidMarkup(detailslogic.CheckableMarkup(markup)) == nil
}

func textButton(iconName, label string, callback func()) *gtk.Button {
	b, _ := gtk.ButtonNewFromIconName(iconName, gtk.ICON_SIZE_BUTTON)
	b.SetLabel(label)
	b.SetAlwaysShowImage(true)
	b.SetHAlign(gtk.ALIGN_START)
	b.Connect("clicked", func() { callback() })
	return b
}

// ShowItems is show_items(): the selection changed; one element opens its detail view, else cards.
func (d *DetailsPanel) ShowItems(items []uilogic.Item) {
	d.nav.SetItems(items)
	var target *uilogic.Item
	if d.opts.Request != nil {
		target = uilogic.DetailTarget(items)
	}
	if target != nil {
		d.openDetail(*target, false, false)
	} else {
		d.showCards()
	}
}

func (d *DetailsPanel) showCards() {
	d.nav.ShowCards()
	d.clear()
	items := d.nav.Items
	if len(items) == 0 {
		d.add(newLabel(uilogic.EmptyHint, "dim", true, false))
	}
	for i, item := range items {
		if i >= uilogic.MaxDetailItems {
			break
		}
		d.add(d.card(item))
	}
	if len(items) > uilogic.MaxDetailItems {
		d.add(newLabel(fmt.Sprintf("… and %d more", len(items)-uilogic.MaxDetailItems), "dim", true, false))
	}
	d.content.ShowAll()
}

// --- detail view ------------------------------------------------------------------------------------

func (d *DetailsPanel) openDetail(item uilogic.Item, back, refresh bool) {
	number, cached := d.nav.Open(item, refresh)
	if cached != nil {
		d.render(item, cached, back)
		return
	}
	d.clear()
	d.nav.CurrentTitle = item.Label
	if d.nav.ShowsBack(back) {
		d.add(d.backButton(back))
	}
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	spinner, _ := gtk.SpinnerNew()
	spinner.Start()
	row.PackStart(spinner, false, false, 0)
	row.PackStart(newLabel("Loading…", "dim", false, false), false, false, 0)
	d.add(row)
	d.content.ShowAll()

	done := func(v any) {
		if !d.nav.Fresh(number) {
			return
		}
		model, ok := v.(*uilogic.Model)
		if !ok {
			d.renderError(item, "The details could not be read.", back)
			return
		}
		d.nav.Store(item, model)
		d.render(item, model, back)
	}
	failed := func(err error) {
		if !d.nav.Fresh(number) {
			return
		}
		text, _ := uilogic.ErrorText(err)
		d.renderError(item, text, back)
	}
	src := d.opts.Source
	typeName, collection := item.Type, uilogic.CollectionID(item.CollectionID)
	var id int64
	if item.ID != nil {
		id = *item.ID
	}
	d.opts.Request(func(ctx context.Context) (any, error) {
		model, err := src.Details(ctx, typeName, id, collection)
		if err != nil {
			return nil, err
		}
		return uilogic.ParseModel(model)
	}, done, failed)
}

// backButton is "<- <title>" of the view left through a target, else "All selected".
func (d *DetailsPanel) backButton(back bool) gtk.IWidget {
	label, tooltip := d.nav.BackLabel()
	b, _ := gtk.ButtonNewFromIconName("go-previous-symbolic", gtk.ICON_SIZE_BUTTON)
	b.SetLabel(label)
	b.SetTooltipText(tooltip)
	b.SetAlwaysShowImage(true)
	b.SetHAlign(gtk.ALIGN_START)
	b.Connect("clicked", func() { d.goBack() })
	return b
}

func (d *DetailsPanel) goBack() {
	if item, back, ok := d.nav.GoBack(); ok {
		d.openDetail(item, back, false)
	} else {
		d.showCards()
	}
}

// OpenTarget opens the detail view of a table row's target; the current view goes onto the trail (its
// back button returns to it).
func (d *DetailsPanel) OpenTarget(target uilogic.Target, label string) {
	if d.opts.Request == nil {
		return
	}
	if item, ok := d.nav.LinkItem(target, label); ok {
		d.openDetail(item, false, false)
	}
}

func (d *DetailsPanel) renderError(item uilogic.Item, message string, back bool) {
	d.clear()
	d.nav.Rendered(item, d.nav.CurrentTitle, back)
	if d.nav.ShowsBack(back) {
		d.add(d.backButton(back))
	}
	d.add(newLabel(item.Label, "", true, false))
	d.add(newLabel(message, "dim", true, true))
	d.add(textButton("view-refresh-symbolic", "Try again", func() { d.openDetail(item, back, true) }))
	d.content.ShowAll()
}

func (d *DetailsPanel) render(item uilogic.Item, model *uilogic.Model, back bool) {
	d.clear()
	title := model.Title
	if title == "" {
		title = item.Label
	}
	d.nav.Rendered(item, title, back)
	if d.nav.ShowsBack(back) {
		d.add(d.backButton(back))
	}
	if model.Unsupported { // no view for this type yet: the short card
		d.add(d.card(item))
		d.content.ShowAll()
		return
	}
	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	if item.Icon != "" {
		head.PackStart(icon(item.Icon), false, false, 0)
	}
	head.PackStart(boldLabel(title, true), true, true, 0)
	refresh := iconButton("view-refresh-symbolic", "Load again", func() { d.openDetail(item, back, true) })
	head.PackEnd(refresh, false, false, 0)
	d.add(head)
	if model.Subtitle != "" {
		d.add(newLabel(model.Subtitle, "dim", true, true))
	}
	// The listing's link first: it knows the route of shared collections.
	if item.Linked && item.Text == "" { // opened from a link: the reference from the view
		item.Text = uilogic.LinkedText(item, model)
	}
	url := item.URL
	if url == "" {
		url = model.URL
	}
	d.add(d.buttons(item, url))
	if w := d.imageWidget(model.Image); w != nil {
		d.add(w)
	}
	// The loaded element knows its short label (a linked item may not): the JupyterLab folder name.
	if item.ShortLabel == "" && model.ShortLabel != nil && *model.ShortLabel != "" {
		item.ShortLabel = *model.ShortLabel
	}
	for _, section := range model.Sections {
		d.add(d.section(section, item))
	}
	for _, note := range model.Notes {
		d.add(newLabel(note, "dim", true, false))
	}
	d.content.ShowAll()
}

// pixbufFromImage is a view model image as a pixbuf scaled to fit (nil when there is none or it cannot be
// read).
func pixbufFromImage(image *uilogic.Image, maxWidth, maxHeight int) *gdk.Pixbuf {
	raw, ok := uilogic.DecodeImage(image)
	if !ok {
		return nil
	}
	loader, err := gdk.PixbufLoaderNew()
	if err != nil {
		return nil
	}
	if _, err := loader.Write(raw); err != nil {
		_ = loader.Close()
		return nil
	}
	if err := loader.Close(); err != nil {
		return nil
	}
	pb, err := loader.GetPixbuf()
	if err != nil || pb == nil {
		return nil
	}
	w, h := pb.GetWidth(), pb.GetHeight()
	if w <= 0 || h <= 0 {
		return nil
	}
	nw, nh := uilogic.FitSize(w, h, maxWidth, maxHeight)
	if nw != w || nh != h {
		if scaled, err := pb.ScaleSimple(nw, nh, gdk.INTERP_BILINEAR); err == nil {
			pb = scaled
		}
	}
	return pb
}

func (d *DetailsPanel) imageWidget(image *uilogic.Image) gtk.IWidget {
	width := d.GetAllocatedWidth() - 30
	if width <= 60 {
		width = 300
	}
	pb := pixbufFromImage(image, width, uilogic.MaxImageHeight)
	if pb == nil {
		return nil
	}
	img, _ := gtk.ImageNewFromPixbuf(pb)
	img.SetHAlign(gtk.ALIGN_START)
	return img
}

func fieldGrid(rows []uilogic.FieldRow, rowSpacing uint) *gtk.Grid {
	grid, _ := gtk.GridNew()
	grid.SetColumnSpacing(12)
	grid.SetRowSpacing(rowSpacing)
	for i, r := range rows {
		grid.Attach(newLabel(r.Label, "dim", true, false), 0, i, 1, 1)
		value := newLabel(r.Text(), "", true, true)
		value.SetHExpand(true)
		grid.Attach(value, 1, i, 1, 1)
	}
	return grid
}

func (d *DetailsPanel) section(section uilogic.Section, item uilogic.Item) gtk.IWidget {
	box := newBox(gtk.ORIENTATION_VERTICAL, 4)
	box.PackStart(boldLabel(section.Title, false), false, false, 0)
	switch section.Kind {
	case "analyses":
		for _, a := range section.Analyses {
			box.PackStart(d.analysis(a, item), false, false, 0)
		}
		return box
	case "text":
		body := newLabel(section.Text, "", true, true)
		if section.Markup != "" && validMarkup(section.Markup) {
			body.SetMarkup(section.Markup)
		}
		box.PackStart(body, false, false, 0)
		return box
	case "image":
		if w := d.imageWidget(section.Image); w != nil {
			box.PackStart(w, false, false, 0)
		} else {
			box.PackStart(newLabel("The image cannot be shown.", "dim", true, false), false, false, 0)
		}
		return box
	case "table":
		grid, _ := gtk.GridNew()
		grid.SetColumnSpacing(12)
		grid.SetRowSpacing(4)
		for col, name := range section.Columns {
			head := newLabel(name, "dim", true, false)
			head.SetHExpand(col == len(section.Columns)-1)
			grid.Attach(head, col, 0, 1, 1)
		}
		for row, cells := range section.Cells {
			for col, cell := range cells {
				grid.Attach(newLabel(cell, "", true, true), col, row+1, 1, 1)
			}
			if row < len(section.Targets) && section.Targets[row] != nil {
				label := ""
				if len(cells) > 0 {
					label = cells[0]
				}
				grid.Attach(d.targetButton(*section.Targets[row], label), len(section.Columns), row+1, 1, 1)
			}
		}
		box.PackStart(grid, false, false, 0)
	default: // fields
		box.PackStart(fieldGrid(section.Fields, 4), false, false, 0)
	}
	return box
}

func (d *DetailsPanel) targetButton(target uilogic.Target, label string) gtk.IWidget {
	b := iconButton("go-next-symbolic", "Show details", func() { d.OpenTarget(target, label) })
	b.SetVAlign(gtk.ALIGN_START)
	return b
}

func (d *DetailsPanel) buttons(item uilogic.Item, url string) *gtk.Box {
	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	if url != "" {
		buttons.PackStart(textButton("web-browser-symbolic", "Open in Chemotion", func() {
			if d.opts.OpenURL != nil {
				d.opts.OpenURL(url)
			}
		}), false, false, 0)
	}
	if item.Text != "" {
		text := item.Text
		buttons.PackStart(textButton("insert-text-symbolic", "Mention in message", func() { d.mention(text) }), false, false, 0)
	}
	return buttons
}

func (d *DetailsPanel) mention(text string) {
	if d.opts.Mention != nil {
		d.opts.Mention(text)
	}
}

// --- analyses (M9) --------------------------------------------------------------------------------

func (d *DetailsPanel) targets() DownloadTargets {
	if d.opts.Targets == nil {
		return DownloadTargets{}
	}
	return d.opts.Targets()
}

// loadPreview loads the preview image of an analysis/attachment once per panel (nil cached too).
func (d *DetailsPanel) loadPreview(kind string, id int64, show func(*eln.Image), number int) {
	if d.opts.Request == nil {
		return
	}
	key := previewKey{kind, id}
	if image, ok := d.previews[key]; ok {
		if image != nil {
			show(image)
		}
		return
	}
	src := d.opts.Source
	d.opts.Request(func(ctx context.Context) (any, error) {
		image, err := src.Preview(ctx, kind, id)
		return image, err
	}, func(v any) {
		image, _ := v.(*eln.Image)
		if len(d.previews) >= uilogic.MaxPreviews {
			d.previews = map[previewKey]*eln.Image{}
		}
		d.previews[key] = image
		if image != nil && number == d.nav.Counter {
			show(image)
		}
	}, func(error) {}) // a missing preview is no error worth a message
}

func toUIImage(image *eln.Image) *uilogic.Image {
	return &uilogic.Image{Mime: image.Mime, Data: image.Data, Encoding: image.Encoding}
}

func (d *DetailsPanel) analysis(a uilogic.Analysis, item uilogic.Item) gtk.IWidget {
	number := d.nav.Counter
	title := a.Title()
	if title == "" {
		title = "Analysis " + strconv.FormatInt(a.ID, 10)
	}
	expander, _ := gtk.ExpanderNew("")
	titleLabel := newLabel(title, "", false, false)
	titleLabel.SetEllipsize(pango.ELLIPSIZE_END)
	titleLabel.SetTooltipText(title)
	expander.SetLabelWidget(titleLabel)
	body := newBox(gtk.ORIENTATION_VERTICAL, 6)
	body.SetMarginStart(12)
	body.SetMarginTop(4)
	body.SetMarginBottom(6)
	if item.Text != "" {
		mention := textButton("insert-text-symbolic", "Mention in message", func() {
			d.mention(detailslogic.AnalysisMention(item.Text, detailslogic.Analysis{ID: a.ID, Name: a.Name}))
		})
		body.PackStart(mention, false, false, 0)
	}
	holder := newBox(gtk.ORIENTATION_VERTICAL, 0) // the preview comes in here
	body.PackStart(holder, false, false, 0)
	if a.Text != "" {
		text := newLabel(a.Text, "", true, true)
		if a.Markup != "" && validMarkup(a.Markup) {
			text.SetMarkup(a.Markup)
		}
		body.PackStart(text, false, false, 0)
	}
	type thumb struct {
		file uilogic.File
		slot *gtk.Box
	}
	var thumbs []thumb
	for _, ds := range a.Datasets {
		body.PackStart(d.dataset(ds, a, item, func(f uilogic.File, slot *gtk.Box) { thumbs = append(thumbs, thumb{f, slot}) }), false, false, 0)
	}
	expander.Add(body)
	loaded := false
	expander.Connect("notify::expanded", func() {
		if !expander.GetExpanded() || loaded {
			return
		}
		loaded = true
		showPreview := func(image *eln.Image) {
			if w := d.imageWidget(toUIImage(image)); w != nil {
				holder.PackStart(w, false, false, 0)
				w.ToWidget().Show()
			}
		}
		// By the preview's attachment id (stateless); ("analysis", id) only as a fallback: the source
		// knows that mapping only from its last Details answer.
		if a.PreviewAttachment != 0 {
			d.loadPreview(eln.PreviewAttachment, a.PreviewAttachment, showPreview, number)
		} else if a.Preview {
			d.loadPreview(eln.PreviewAnalysis, a.ID, showPreview, number)
		}
		for _, t := range thumbs {
			slot := t.slot
			d.loadPreview(eln.PreviewAttachment, t.file.ID, func(image *eln.Image) {
				if pb := pixbufFromImage(toUIImage(image), 160, 100); pb != nil {
					img, _ := gtk.ImageNewFromPixbuf(pb)
					img.SetHAlign(gtk.ALIGN_START)
					slot.PackStart(img, false, false, 0)
					img.Show()
				}
			}, number)
		}
	})
	return expander
}

func (d *DetailsPanel) dataset(ds uilogic.Dataset, a uilogic.Analysis, item uilogic.Item, thumb func(uilogic.File, *gtk.Box)) gtk.IWidget {
	box := newBox(gtk.ORIENTATION_VERTICAL, 4)
	name := ds.Name
	if name == "" {
		name = "Dataset"
	}
	text := "<b>" + uilogic.MarkupEscape(name) + "</b>"
	if ds.Instrument != "" {
		text += "  <span alpha='60%'>" + uilogic.MarkupEscape(ds.Instrument) + "</span>"
	}
	box.PackStart(markupLabel(text, false), false, false, 0)
	if len(ds.Rows) > 0 {
		box.PackStart(fieldGrid(ds.Rows, 2), false, false, 0)
	}
	for _, f := range ds.Files {
		box.PackStart(d.fileRow(f, a, item, thumb), false, false, 0)
	}
	return box
}

func (d *DetailsPanel) fileRow(f uilogic.File, a uilogic.Analysis, item uilogic.Item, thumb func(uilogic.File, *gtk.Box)) gtk.IWidget {
	box := newBox(gtk.ORIENTATION_VERTICAL, 2)
	line := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	line.PackStart(icon("text-x-generic-symbolic"), false, false, 0)
	name := newLabel(f.Name, "", false, true)
	name.SetEllipsize(pango.ELLIPSIZE_MIDDLE)
	name.SetTooltipText(f.Name)
	line.PackStart(name, true, true, 0)
	if size := humanSize(f.Size); size != "" {
		line.PackStart(newLabel(size, "dim", true, false), false, false, 0)
	}
	button, _ := gtk.MenuButtonNew()
	img, _ := gtk.ImageNewFromIconName("view-more-symbolic", gtk.ICON_SIZE_BUTTON)
	button.SetImage(img)
	button.SetRelief(gtk.RELIEF_NONE)
	button.SetTooltipText("Open or download")
	status := newLabel("", "dim", true, true)
	status.SetNoShowAll(true)
	say := func(text string) {
		status.SetText(text)
		status.SetVisible(text != "")
	}
	// Rows are built when the popover opens: JupyterLab may come or go meanwhile.
	pop, _ := gtk.PopoverNew(button)
	menu := newBox(gtk.ORIENTATION_VERTICAL, 0)
	menu.SetBorderWidth(6)
	pop.Add(menu)
	button.SetPopover(pop)
	pop.Connect("show", func() {
		menu.GetChildren().Foreach(func(c any) {
			if w, ok := c.(*gtk.Widget); ok {
				menu.Remove(w)
			}
		})
		rows := []struct {
			text string
			run  func()
		}{
			{"Open", func() { d.fileAction("open", item, a, f, say) }},
			{"Download to…", func() { d.fileAction("to", item, a, f, say) }},
		}
		if d.targets().Jupyter != nil {
			jup := struct {
				text string
				run  func()
			}{"Download to JupyterLab", func() { d.fileAction("jupyter", item, a, f, say) }}
			rows = []struct {
				text string
				run  func()
			}{rows[0], jup, rows[1]}
		}
		if item.Text != "" {
			rows = append(rows, struct {
				text string
				run  func()
			}{"Mention in message", func() {
				d.mention(detailslogic.FileMention(item.Text, detailslogic.Analysis{ID: a.ID, Name: a.Name},
					detailslogic.File{ID: f.ID, Name: f.Name}))
			}})
		}
		for _, r := range rows {
			r := r
			row, _ := gtk.ModelButtonNew()
			_ = row.SetProperty("text", r.text)
			row.Connect("clicked", func() {
				pop.Popdown()
				glib.IdleAdd(func() bool { r.run(); return false })
			})
			menu.PackStart(row, false, false, 0)
		}
		menu.ShowAll()
	})
	line.PackEnd(button, false, false, 0)
	box.PackStart(line, false, false, 0)
	if f.Thumb {
		slot := newBox(gtk.ORIENTATION_HORIZONTAL, 0)
		box.PackStart(slot, false, false, 0)
		thumb(f, slot)
	}
	box.PackStart(status, false, false, 0)
	return box
}

func humanSize(size int64) string {
	if size < 0 {
		return ""
	}
	return detailslogic.HumanSize(size)
}

// fileAction is "open" | "jupyter" | "to": choose the target path, confirm a big file, download it through
// the worker, then open it / sync it / say where it went.
func (d *DetailsPanel) fileAction(mode string, item uilogic.Item, a uilogic.Analysis, f uilogic.File, say func(string)) {
	if d.opts.Request == nil {
		return
	}
	targets := d.targets()
	logicItem := uilogic.LogicItem(item)
	la, lf := detailslogic.Analysis{ID: a.ID, Name: a.Name}, detailslogic.File{ID: f.ID, Name: f.Name}
	var path string
	switch mode {
	case "to":
		d.chooseTarget(f, func(chosen string) { d.confirmAndDownload(chosen, mode, f, say, targets) })
		return
	case "jupyter":
		if targets.Jupyter == nil {
			say("JupyterLab is not available in this conversation.")
			return
		}
		if f.Size > jupyter.MaxTransferBytes && f.Size >= 0 {
			say(fmt.Sprintf("%s is %s: too large for JupyterLab (at most %d MB). Use “Download to…” instead.",
				f.Name, humanSize(f.Size), jupyter.MaxTransferBytes>>20))
			return
		}
		path = detailslogic.JupyterPath(targets.Jupyter.Exchange, logicItem, la, lf)
	default:
		downloads := targets.Downloads
		if downloads == "" {
			downloads = filepath.Join(os.TempDir(), "chem-assistent-explorer")
		}
		path = detailslogic.OpenPath(downloads, lf)
		if st, err := os.Stat(path); err == nil && f.Size >= 0 && st.Size() == f.Size {
			d.finished(path, mode, say, targets)
			return
		}
	}
	d.confirmAndDownload(path, mode, f, say, targets)
}

// chooseTarget asks where to save ("Download to…").
func (d *DetailsPanel) chooseTarget(f uilogic.File, chosen func(path string)) {
	var parent gtk.IWindow
	if top, err := d.GetToplevel(); err == nil {
		if w, ok := top.(*gtk.Window); ok {
			parent = w
		}
	}
	dialog, err := gtk.FileChooserNativeDialogNew("Download to…", parent, gtk.FILE_CHOOSER_ACTION_SAVE, "Save", "Cancel")
	if err != nil {
		return
	}
	dialog.SetCurrentName(detailslogic.SanitizeName(f.Name, "file"))
	dialog.SetDoOverwriteConfirmation(true)
	d.keep[dialog] = true // native dialogs stay referenced until they answer
	dialog.Connect("response", func(_ *gtk.FileChooserNativeDialog, code int) {
		name := dialog.GetFilename()
		delete(d.keep, dialog)
		if gtk.ResponseType(code) == gtk.RESPONSE_ACCEPT && name != "" {
			chosen(name)
		}
	})
	dialog.Show()
}

func (d *DetailsPanel) confirmAndDownload(path, mode string, f uilogic.File, say func(string), targets DownloadTargets) {
	if !detailslogic.NeedsConfirmation(sizeAny(f.Size)) {
		d.download(path, mode, f, say, targets, detailslogic.MaxDownloadBytes)
		return
	}
	var parent gtk.IWindow
	if top, err := d.GetToplevel(); err == nil {
		if w, ok := top.(*gtk.Window); ok {
			parent = w
		}
	}
	dialog := gtk.MessageDialogNew(parent, gtk.DIALOG_MODAL, gtk.MESSAGE_QUESTION, gtk.BUTTONS_NONE, "Download a large file?")
	dialog.FormatSecondaryText("%s is %s. Download it anyway?", f.Name, humanSize(f.Size))
	_, _ = dialog.AddButton("Cancel", gtk.RESPONSE_CANCEL)
	_, _ = dialog.AddButton("Download", gtk.RESPONSE_OK)
	dialog.Connect("response", func(_ *gtk.MessageDialog, code int) {
		dialog.Destroy()
		if gtk.ResponseType(code) == gtk.RESPONSE_OK {
			d.download(path, mode, f, say, targets, eln.NoLimit)
		}
	})
	dialog.Show()
}

func sizeAny(size int64) any {
	if size < 0 {
		return nil
	}
	return size
}

func (d *DetailsPanel) download(path, mode string, f uilogic.File, say func(string), targets DownloadTargets, maxBytes int64) {
	say("Downloading…")
	src := d.opts.Source
	d.opts.Request(func(ctx context.Context) (any, error) {
		return src.Download(ctx, f.ID, path, maxBytes)
	}, func(any) { d.finished(path, mode, say, targets) }, func(err error) {
		text, _ := uilogic.ErrorText(err)
		say("Download failed: " + text)
	})
}

func (d *DetailsPanel) finished(path, mode string, say func(string), targets DownloadTargets) {
	switch mode {
	case "open":
		say("Opened " + filepath.Base(path))
		if !OpenFile(path) {
			say("Saved to " + path + ", but it cannot be opened")
		}
	case "jupyter":
		j := targets.Jupyter
		relative := path
		if j != nil {
			relative = detailslogic.RelativeToExchange(j.Exchange, path)
		}
		say("Sending to JupyterLab…")
		deliver := d.opts.Deliver
		go func() {
			var text string
			if j == nil {
				text = "Saved locally (" + relative + "), but not sent to JupyterLab: no JupyterLab"
			} else if notes, err := j.Sync(); err != nil {
				text = "Saved locally (" + relative + "), but not sent to JupyterLab: " + err.Error()
			} else {
				text = "Saved to JupyterLab: " + relative + "\n" + strings.Join(notes, "\n")
				text = strings.TrimRight(text, "\n")
			}
			deliver(func() { say(text) })
		}()
	default:
		say("Saved to " + path)
	}
}

// OpenFile opens a local file with the system's program (replaceable in tests); false when it cannot.
var OpenFile = func(path string) bool {
	return gtkx.ShowURI(gtkx.FileURI(path)) == nil
}

// --- short cards ----------------------------------------------------------------------------------

func (d *DetailsPanel) card(item uilogic.Item) gtk.IWidget {
	frame, _ := gtk.FrameNew("")
	box := newBox(gtk.ORIENTATION_VERTICAL, 8)
	box.SetBorderWidth(10)
	frame.Add(box)
	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	if item.Icon != "" {
		head.PackStart(icon(item.Icon), false, false, 0)
	}
	head.PackStart(boldLabel(item.Label, true), true, true, 0)
	box.PackStart(head, false, false, 0)

	grid, _ := gtk.GridNew()
	grid.SetColumnSpacing(12)
	grid.SetRowSpacing(4)
	for i, r := range uilogic.DetailRows(item) {
		grid.Attach(newLabel(r.Label, "dim", true, false), 0, i, 1, 1)
		value := newLabel(r.Value, "", true, true)
		value.SetHExpand(true)
		grid.Attach(value, 1, i, 1, 1)
	}
	box.PackStart(grid, false, false, 0)

	buttons := d.buttons(item, item.URL)
	if d.opts.Request != nil && len(d.nav.Items) > 1 && uilogic.DetailTarget([]uilogic.Item{item}) != nil {
		buttons.PackStart(textButton("go-next-symbolic", "Show details", func() { d.openDetail(item, true, false) }), false, false, 0)
	}
	box.PackStart(buttons, false, false, 0)
	return frame
}
