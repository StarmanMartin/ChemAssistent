package ui

import (
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/resultview"
)

// linksBox is app.py's Links tab, now the content of the header's links popover: every link of one
// conversation once per URL, in sections (Chemotion elements, JupyterLab notebooks, exchanged files).
// Each conversation has its own; the header shows the active one's. Main thread only.
type linksBox struct {
	scroller *gtk.ScrolledWindow
	boxes    map[string]*gtk.Box
	links    resultview.Links
}

func newLinksBox() *linksBox {
	l := &linksBox{boxes: map[string]*gtk.Box{}}
	content := newBox(gtk.ORIENTATION_VERTICAL, 12)
	content.SetBorderWidth(10)
	for _, name := range app.LinkSections {
		box := newBox(gtk.ORIENTATION_VERTICAL, 2)
		box.PackStart(newLabel(name, "dim", true, false), false, false, 0)
		box.SetNoShowAll(true) // shown with its first link
		content.PackStart(box, false, false, 0)
		l.boxes[name] = box
	}
	l.scroller, _ = gtk.ScrolledWindowNew(nil, nil)
	l.scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	l.scroller.SetMinContentWidth(380)
	l.scroller.SetMaxContentHeight(380)
	l.scroller.SetPropagateNaturalHeight(true)
	l.scroller.Add(content)
	content.Show()
	l.scroller.Show()
	return l
}

// Widget is the scrolled list.
func (l *linksBox) Widget() gtk.IWidget { return l.scroller }

// Count is the number of links.
func (l *linksBox) Count() int { return l.links.Count() }

// Add adds a link, once per URL; false when it was a repeat.
func (l *linksBox) Add(link app.Link) bool {
	if !l.links.Add(link) {
		return false
	}
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	row.PackStart(linkRow(link.Text, link.URL, link.URL), false, false, 0)
	if link.Source != "" {
		hint := newLabel(link.Source, "dim", false, false)
		hint.SetEllipsize(pango.ELLIPSIZE_END)
		row.PackStart(hint, true, true, 0)
	}
	section := l.boxes[link.Section]
	section.PackStart(row, false, false, 0)
	section.SetNoShowAll(false)
	section.ShowAll()
	return true
}
