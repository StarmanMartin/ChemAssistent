package ui

import (
	"fmt"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// ResultsView is what the window needs of the Results panel (round 2: a plain Paned slot next to the
// chat; round 3: a tab of the dock). The real panel is the work of results*.go; PlaceholderResults
// stands in until it is wired into cmd/chem-assistent.
type ResultsSink interface {
	AddCard(app.CardAdded)
	UpdateCard(app.CardView)
	RemoveCard(number int)
	AddLink(app.LinkAdded)
	Widget() gtk.IWidget
}

// The real Results panel (results.go) is one.
var _ ResultsSink = (*ResultsView)(nil)

// PlaceholderResults lists the cards and links as lines of text (no editor, no Run button).
type PlaceholderResults struct {
	box    *gtk.Box
	cards  map[int]*gtk.Label
	titles map[int]string
	links  *gtk.Box
}

// NewPlaceholderResults makes the stand-in panel.
func NewPlaceholderResults() *PlaceholderResults {
	p := &PlaceholderResults{box: newBox(gtk.ORIENTATION_VERTICAL, 6), cards: map[int]*gtk.Label{}, titles: map[int]string{}}
	p.box.SetBorderWidth(10)
	p.box.PackStart(newLabel("Results", "results-heading", false, false), false, false, 0)
	p.links = newBox(gtk.ORIENTATION_VERTICAL, 2)
	p.box.PackEnd(p.links, false, false, 0)
	return p
}

// Widget is the panel.
func (p *PlaceholderResults) Widget() gtk.IWidget { return p.box }

// AddCard shows a line for the card.
func (p *PlaceholderResults) AddCard(e app.CardAdded) {
	l := newLabel("", "dim", true, false)
	p.cards[e.Card.Number] = l
	p.titles[e.Card.Number] = fmt.Sprintf("#%d %s", e.Card.Number, e.Card.Purpose)
	p.box.PackStart(l, false, false, 0)
	p.UpdateCard(e.Card)
	l.Show()
}

// UpdateCard refreshes its state.
func (p *PlaceholderResults) UpdateCard(v app.CardView) {
	if l := p.cards[v.Number]; l != nil {
		l.SetText(fmt.Sprintf("%s · %s · %s", p.titles[v.Number], v.State, v.Status))
	}
}

// RemoveCard drops the line.
func (p *PlaceholderResults) RemoveCard(number int) {
	if l := p.cards[number]; l != nil {
		l.Destroy()
		delete(p.cards, number)
	}
}

// AddLink adds a link line.
func (p *PlaceholderResults) AddLink(e app.LinkAdded) {
	l := newLabel(e.Link.Section+": "+e.Link.Text, "dim", true, false)
	p.links.PackStart(l, false, false, 0)
	l.Show()
}
