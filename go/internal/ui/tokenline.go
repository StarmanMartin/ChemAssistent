package ui

import (
	"html"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// tokenLine is the dim line under a tab's conversation (G13, T37): "last 3.2k/0.4k · total 12.3k/1.1k"
// (in/out tokens), the exact numbers in the tooltip. It stays hidden while the total is unknown (a CLI
// agent, a server that reports no usage, no request yet).
type tokenLine struct {
	label *gtk.Label
}

func newTokenLine() *tokenLine {
	l := newLabel("", "dim-label", false, false)
	l.SetNoShowAll(true)
	l.SetHAlign(gtk.ALIGN_END)
	l.SetMarginEnd(10)
	l.SetMarginBottom(2)
	l.SetSelectable(false)
	return &tokenLine{label: l}
}

// Set shows the numbers (hidden when the total is unknown).
func (t *tokenLine) Set(u app.UsageChanged) {
	text := app.UsageLine(u.Last, u.Total)
	if text == "" {
		t.label.Hide()
		return
	}
	t.label.SetMarkup(`<span size="small">` + html.EscapeString(text) + `</span>`)
	t.label.SetTooltipText(app.UsageTooltip(u.Last, u.Total))
	t.label.Show()
}

// Text is the shown text ("" while hidden).
func (t *tokenLine) Text() string {
	if !t.label.GetVisible() {
		return ""
	}
	s, _ := t.label.GetText()
	return s
}

// Tooltip is the line's tooltip.
func (t *tokenLine) Tooltip() string {
	s, _ := t.label.GetTooltipText()
	return s
}

// TokenLine is the tab's token line text ("" while hidden), for tests and screenshots.
func (t *Tab) TokenLine() string { return t.tokens.Text() }

// TokenTooltip is the token line's tooltip.
func (t *Tab) TokenTooltip() string { return t.tokens.Tooltip() }

// notebookLink is the small "Notebook" link next to the token line: the conversation's notebook (the
// Links menu's "Conversation" section), its copy in JupyterLab once uploaded, else the local file.
// Hidden until the conversation has been saved.
type notebookLink struct {
	button  *gtk.Button
	url     string
	jupyter bool
}

func newNotebookLink() *notebookLink {
	n := &notebookLink{}
	n.button, _ = gtk.ButtonNew()
	n.button.SetRelief(gtk.RELIEF_NONE)
	n.button.SetNoShowAll(true)
	n.button.SetVAlign(gtk.ALIGN_CENTER)
	n.button.SetMarginBottom(2)
	addClass(n.button, "notebook-link")
	label := newLabel("", "dim-label", false, false)
	label.SetMarkup(`<span size="small">Notebook</span>`)
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	if img, err := gtk.ImageNewFromIconName("text-x-generic-symbolic", gtk.ICON_SIZE_MENU); err == nil {
		box.PackStart(img, false, false, 0)
	}
	box.PackStart(label, false, false, 0)
	box.ShowAll()
	n.button.Add(box)
	n.button.Connect("clicked", func() {
		if n.url != "" && OpenURL != nil {
			OpenURL(n.url)
		}
	})
	return n
}

// Offer takes a link of the "Conversation" section: the JupyterLab copy wins over the local file.
func (n *notebookLink) Offer(link app.Link) {
	if link.Section != "Conversation" || link.URL == "" {
		return
	}
	jupyter := link.Text == app.JupyterNotebookText
	if n.jupyter && !jupyter {
		return
	}
	n.url, n.jupyter = link.URL, jupyter
	if jupyter {
		n.button.SetTooltipText("Open the conversation notebook in JupyterLab")
	} else {
		n.button.SetTooltipText("Open the conversation notebook (this computer)")
	}
	n.button.Show()
}

// NotebookURL is what the tab's notebook link opens ("" while hidden), for tests.
func (t *Tab) NotebookURL() string {
	if !t.notebook.button.GetVisible() {
		return ""
	}
	return t.notebook.url
}

// NotebookButton is the tab's notebook link (tests).
func (t *Tab) NotebookButton() *gtk.Button { return t.notebook.button }
