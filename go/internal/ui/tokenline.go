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
