package ui

import (
	"log"
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/resultview"
)

// linkRow is app.py's link_row: a flat button that opens target (a URL or file URI) on click.
// A long name must not widen the panel (ellipsized; the tooltip has the whole text).
func linkRow(text, tooltip, target string) *gtk.Button {
	b, _ := gtk.ButtonNewWithLabel(text)
	b.SetRelief(gtk.RELIEF_NONE)
	b.SetHAlign(gtk.ALIGN_START)
	if child, err := b.GetChild(); err == nil {
		if l, ok := child.(*gtk.Label); ok {
			l.SetEllipsize(pango.ELLIPSIZE_END)
		}
	}
	b.SetTooltipText(tooltip)
	b.Connect("clicked", func() { OpenURL(target) })
	return b
}

// textBlock is app.py's text_block: selectable monospace text (already clipped by resultview).
func textBlock(text string, css ...string) *gtk.Label {
	l := newLabel(text, "request-output", true, true)
	for _, c := range css {
		addClass(l, c)
	}
	l.SetVAlign(gtk.ALIGN_START)
	return l
}

// imageWidget is app.py's image_widget: a base64 PNG (a JupyterLab figure), at most
// resultview.MaxImageWidth wide; nil when it cannot be read.
func imageWidget(data string) gtk.IWidget {
	raw, err := resultview.DecodeImage(data)
	if err != nil {
		return nil
	}
	loader, err := gdk.PixbufLoaderNewWithType("png")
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
	if w, h := resultview.ScaledSize(pb.GetWidth(), pb.GetHeight()); w != pb.GetWidth() {
		if small, err := pb.ScaleSimple(w, h, gdk.INTERP_BILINEAR); err == nil {
			pb = small
		}
	}
	img, err := gtk.ImageNewFromPixbuf(pb)
	if err != nil {
		return nil
	}
	img.SetHAlign(gtk.ALIGN_START)
	return img
}

// tableCreated is a test hook: the tables that were built.
var tableCreated func(*gtk.TreeView)

// tableWidget is app.py's table_widget: a sortable table; rows with a URL open it when clicked.
func tableWidget(v resultview.View) gtk.IWidget {
	n := len(v.Columns)
	types := make([]glib.Type, n+2) // + URL, + link icon name
	for i := range types {
		types[i] = glib.TYPE_STRING
	}
	store, err := gtk.ListStoreNew(types...)
	if err != nil {
		return newLabel("", "", false, false)
	}
	cols := make([]int, n+2)
	for i := range cols {
		cols[i] = i
	}
	for i, row := range v.Rows {
		values := make([]interface{}, 0, n+2)
		for _, cell := range row {
			values = append(values, cell)
		}
		url, iconName := "", ""
		if v.HasURLs && i < len(v.URLs) {
			url = v.URLs[i]
		}
		if url != "" {
			iconName = "web-browser-symbolic"
		}
		values = append(values, url, iconName)
		if err := store.Set(store.Append(), cols, values); err != nil {
			log.Printf("results: table row: %v", err)
		}
	}
	view, _ := gtk.TreeViewNewWithModel(store)
	view.SetEnableSearch(false)
	view.SetGridLines(gtk.TREE_VIEW_GRID_LINES_BOTH)
	if v.HasURLs {
		renderer, _ := gtk.CellRendererPixbufNew()
		if col, err := gtk.TreeViewColumnNewWithAttribute("", renderer, "icon-name", n+1); err == nil {
			view.AppendColumn(col)
		}
		view.SetActivateOnSingleClick(true)
		view.SetTooltipText(resultview.RowLinkTooltip)
		view.Connect("row-activated", func(_ *gtk.TreeView, path *gtk.TreePath, _ *gtk.TreeViewColumn) {
			iter, err := store.GetIter(path)
			if err != nil {
				return
			}
			value, err := store.GetValue(iter, n)
			if err != nil {
				return
			}
			if url, _ := value.GetString(); url != "" {
				OpenURL(url)
			}
		})
	}
	for i, name := range v.Columns {
		renderer, _ := gtk.CellRendererTextNew()
		_ = renderer.SetProperty("ellipsize", int(pango.ELLIPSIZE_END))
		col, err := gtk.TreeViewColumnNewWithAttribute(strings.ReplaceAll(name, "_", "__"), renderer, "text", i)
		if err != nil {
			continue
		}
		col.SetResizable(true)
		col.SetSortColumnID(i)
		col.SetMinWidth(60)
		view.AppendColumn(col)
	}
	if tableCreated != nil {
		tableCreated(view)
	}
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
	scroller.SetShadowType(gtk.SHADOW_IN)
	scroller.SetMinContentHeight(min(len(v.Rows)+1, resultview.MaxTableRows)*26 + 6)
	scroller.Add(view)
	return scroller
}

// resultWidget is app.py's result_widget for a built view.
func resultWidget(v resultview.View) gtk.IWidget {
	switch v.Kind {
	case resultview.KindTable:
		return tableWidget(v)
	case resultview.KindSections:
		box := newBox(gtk.ORIENTATION_VERTICAL, 6)
		for _, part := range v.Parts {
			if part.Title != "" {
				box.PackStart(newLabel(part.Title, "dim", true, false), false, false, 0)
			}
			box.PackStart(resultWidget(*part.View), false, false, 0)
		}
		return box
	}
	return textBlock(v.Text)
}

// exchangeSection adds the figures, exchanged files, notes and the notebook link of a run.
func exchangeSection(box *gtk.Box, p resultview.Page) {
	for _, data := range p.Images {
		if img := imageWidget(data); img != nil {
			box.PackStart(img, false, false, 0)
		}
	}
	if len(p.Files) > 0 {
		box.PackStart(newLabel(resultview.FilesTitle, "dim", true, false), false, false, 0)
		for _, f := range p.Files {
			box.PackStart(linkRow(f.Name, f.Path, f.URI), false, false, 0)
		}
	}
	for _, note := range p.Notes {
		box.PackStart(newLabel(note, "dim", true, true), false, false, 0)
	}
	if p.NotebookURL != "" {
		box.PackStart(linkRow(resultview.NotebookLabel, p.NotebookURL, p.NotebookURL), false, false, 0)
	}
}

// resultPage is app.py's result_page: the content of one result below a card, scrolled.
func resultPage(p resultview.Page) gtk.IWidget {
	box := newBox(gtk.ORIENTATION_VERTICAL, 6)
	box.SetBorderWidth(10)
	if p.JobNote != "" {
		box.PackStart(newLabel(p.JobNote, "dim", true, false), false, false, 0)
	}
	if p.Stdout != "" {
		box.PackStart(newLabel(resultview.OutputTitle, "dim", true, false), false, false, 0)
		box.PackStart(textBlock(p.Stdout), false, false, 0)
	}
	if p.Error != "" {
		box.PackStart(textBlock(p.Error, "request-error"), false, false, 0)
	}
	if p.Result != nil {
		row := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
		row.PackStart(newLabel(resultview.ResultTitle, "dim", true, false), true, true, 0)
		copyBtn, _ := gtk.ButtonNewWithLabel(resultview.CopyJSONLabel)
		copyBtn.SetRelief(gtk.RELIEF_NONE)
		text := p.ResultJSON
		copyBtn.Connect("clicked", func() {
			if cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD); err == nil {
				cb.SetText(text)
			}
		})
		row.PackEnd(copyBtn, false, false, 0)
		box.PackStart(row, false, false, 0)
		box.PackStart(resultWidget(*p.Result), false, false, 0)
	}
	exchangeSection(box, p)
	if box.GetChildren().Length() == 0 {
		box.PackStart(newLabel(resultview.NothingText, "dim", true, false), false, false, 0)
	}
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.Add(box)
	return scroller
}
