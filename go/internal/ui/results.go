package ui

import (
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/resultview"
)

// ResultsView is app.py's ResultsPanel: one tab per card (its code to confirm on top and, once it
// ran, its output below). Tabs of waiting or running code stay; the oldest finished ones are
// dropped by the app (CardRemoved). "Links" collects every link the conversation showed; it
// appears with the first link, is the first tab and is never dropped. Main thread only.
type ResultsView struct {
	box     *gtk.Box
	counter *gtk.Label
	empty   *gtk.Label
	tabs    *gtk.Notebook

	cards map[int]*requestCard
	links resultview.Links

	linksPage  gtk.IWidget
	linksLabel *gtk.Label
	linkBoxes  map[string]*gtk.Box

	// OnWaiting is called with the number of cards waiting for the user when it changes (the
	// window may show it); nil = nobody listens.
	OnWaiting func(n int)
	// OnClosed is called with the card's number when the user closed its tab (not for CardRemoved):
	// the window tells the app (Conversation.ForgetCard).
	OnClosed func(number int)
}

// NewResultsView builds the panel (heading, empty hint, hidden notebook).
func NewResultsView() *ResultsView {
	r := &ResultsView{box: newBox(gtk.ORIENTATION_VERTICAL, 0), cards: map[int]*requestCard{}, linkBoxes: map[string]*gtk.Box{}}
	head := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	head.SetBorderWidth(10)
	head.PackStart(newLabel(resultview.ResultsTitle, "results-heading", false, false), false, false, 0)
	r.counter = newLabel("", "dim", false, false)
	head.PackStart(r.counter, false, false, 0)
	r.box.PackStart(head, false, false, 0)

	r.empty = newLabel(resultview.EmptyHint, "dim", true, false)
	r.empty.SetMarginStart(10)
	r.empty.SetMarginEnd(10)
	r.empty.SetMarginBottom(8)
	// Hidden with the first code tab; a ShowAll of the window must not bring it back.
	r.empty.SetNoShowAll(true)
	r.empty.Show()
	r.box.PackStart(r.empty, false, false, 0)

	r.tabs, _ = gtk.NotebookNew()
	r.tabs.SetScrollable(true)
	r.tabs.SetNoShowAll(true) // shown with the first tab
	r.box.PackStart(r.tabs, true, true, 0)
	return r
}

// Widget is the panel for the dock.
func (r *ResultsView) Widget() gtk.IWidget { return r.box }

// Waiting is the number of cards waiting for the user.
func (r *ResultsView) Waiting() int {
	n := 0
	for _, c := range r.cards {
		if c.state == app.StateWaiting {
			n++
		}
	}
	return n
}

// AddCard is a new tab (CardAdded). The card's Run/Reject/Cancel buttons call ev.Handle.
func (r *ResultsView) AddCard(ev app.CardAdded) {
	var handle CardHandle
	if ev.Handle != nil {
		handle = ev.Handle
	}
	r.addCard(ev.Card, handle)
}

func (r *ResultsView) addCard(v app.CardView, handle CardHandle) *requestCard {
	r.empty.Hide()
	c := newRequestCard(v, handle)
	c.SetMarginStart(10)
	c.SetMarginEnd(10)
	c.SetMarginTop(10)
	c.SetMarginBottom(10)
	c.SetVAlign(gtk.ALIGN_START) // its natural height, not the whole tab
	r.cards[v.Number] = c
	code, _ := gtk.ScrolledWindowNew(nil, nil)
	code.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	code.Add(c)
	c.page, _ = gtk.PanedNew(gtk.ORIENTATION_VERTICAL)
	c.page.Pack1(code, true, false)
	c.page.ShowAll()
	r.tabs.Show()
	r.tabs.SetCurrentPage(r.tabs.AppendPage(c.page, r.tabLabel(c, v)))
	r.updateCounter()
	if v.Actions {
		c.run.GrabFocus()
	}
	if v.Result != nil {
		r.setResult(c, v)
	}
	return c
}

// UpdateCard shows a card's new state (CardChanged): dot, status line, buttons and, once it ran,
// the result below the code.
func (r *ResultsView) UpdateCard(v app.CardView) {
	c := r.cards[v.Number]
	if c == nil {
		return
	}
	c.apply(v)
	r.updateTab(c)
	if v.Result != nil && !c.resultSet {
		r.setResult(c, v)
	}
	r.updateCounter()
}

// RemoveCard closes a card's tab (CardRemoved); an unknown number (closed by the user) is ignored.
func (r *ResultsView) RemoveCard(number int) {
	c := r.cards[number]
	if c == nil {
		return
	}
	delete(r.cards, number)
	if n := r.tabs.PageNum(c.page); n >= 0 {
		r.tabs.RemovePage(n)
	}
	if len(r.cards) == 0 {
		r.empty.Show()
	}
	r.updateCounter()
}

// setResult puts the output below the card's code, in the same tab.
func (r *ResultsView) setResult(c *requestCard, v app.CardView) {
	c.resultSet = true
	page := resultPage(resultview.BuildPage(v.Result))
	page.ToWidget().ShowAll()
	c.page.Pack2(page, true, false)
	// The code keeps its natural height, at most half of the tab.
	_, natural := c.GetPreferredHeight()
	c.page.SetPosition(min(natural+20, r.tabs.GetAllocatedHeight()/2))
}

func (r *ResultsView) tabLabel(c *requestCard, v app.CardView) gtk.IWidget {
	tab := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	c.dot = newLabel("●", "tab-state", false, false)
	tab.PackStart(c.dot, false, false, 0)
	title := resultview.TabTitle(v.Number, v.RawPurpose)
	text := newLabel(title, "", false, false)
	text.SetEllipsize(pango.ELLIPSIZE_END)
	text.SetWidthChars(min(len([]rune(title)), resultview.TabTitleWidth))
	text.SetMaxWidthChars(resultview.TabTitleWidth)
	tab.PackStart(text, true, true, 0)
	c.closeBtn = iconButton("window-close-symbolic", "Close this tab", func() { r.closeTab(c) })
	c.closeBtn.SetNoShowAll(true) // only once the code is decided and ran or failed
	tab.PackStart(c.closeBtn, false, false, 0)
	tab.SetTooltipText(v.Purpose)
	r.updateTab(c)
	tab.ShowAll()
	return tab
}

func (r *ResultsView) updateTab(c *requestCard) {
	if sc, err := c.dot.GetStyleContext(); err == nil {
		for _, s := range resultview.States {
			sc.RemoveClass(s)
		}
		sc.AddClass(c.state)
	}
	c.dot.SetTooltipText(resultview.DotTooltip(c.state))
	c.closeBtn.SetVisible(resultview.Closable(c.state))
}

// closeTab is the tab's close button; OnClosed tells the app (a later CardRemoved is ignored).
func (r *ResultsView) closeTab(c *requestCard) {
	r.RemoveCard(c.number)
	if r.OnClosed != nil {
		r.OnClosed(c.number)
	}
}

func (r *ResultsView) updateCounter() {
	n := r.Waiting()
	r.counter.SetText(resultview.Counter(n))
	if top, err := r.box.GetToplevel(); err == nil {
		if win, ok := top.(*gtk.Window); ok {
			win.SetUrgencyHint(n > 0 && !win.IsActive())
		}
	}
	if r.OnWaiting != nil {
		r.OnWaiting(n)
	}
}

// AddLink adds a link to the Links tab (LinkAdded), once per URL.
func (r *ResultsView) AddLink(ev app.LinkAdded) {
	link := ev.Link
	if !r.links.Add(link) {
		return
	}
	if r.linksPage == nil {
		r.buildLinksTab()
	}
	row := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	row.PackStart(linkRow(link.Text, link.URL, link.URL), false, false, 0)
	if link.Source != "" {
		hint := newLabel(link.Source, "dim", false, false)
		hint.SetEllipsize(pango.ELLIPSIZE_END)
		row.PackStart(hint, true, true, 0)
	}
	section := r.linkBoxes[link.Section]
	section.PackStart(row, false, false, 0)
	section.SetNoShowAll(false)
	section.ShowAll()
	r.linksLabel.SetText(resultview.LinksLabel(r.links.Count()))
}

func (r *ResultsView) buildLinksTab() {
	content := newBox(gtk.ORIENTATION_VERTICAL, 12)
	content.SetBorderWidth(10)
	for _, name := range app.LinkSections {
		box := newBox(gtk.ORIENTATION_VERTICAL, 2)
		box.PackStart(newLabel(name, "dim", true, false), false, false, 0)
		box.SetNoShowAll(true) // shown with its first link
		content.PackStart(box, false, false, 0)
		r.linkBoxes[name] = box
	}
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.Add(content)
	tab := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	tab.PackStart(icon("web-browser-symbolic"), false, false, 0)
	r.linksLabel = newLabel(resultview.LinksLabel(0), "", false, false)
	tab.PackStart(r.linksLabel, false, false, 0)
	tab.SetTooltipText(resultview.LinksTooltip)
	tab.ShowAll()
	scroller.ShowAll()
	r.linksPage = scroller
	var current gtk.IWidget
	if n := r.tabs.GetCurrentPage(); n >= 0 {
		current, _ = r.tabs.GetNthPage(n)
	}
	r.tabs.Show()
	r.tabs.InsertPage(scroller, tab, 0) // Links stays the first tab
	if current != nil {
		r.tabs.SetCurrentPage(r.tabs.PageNum(current))
	}
}
