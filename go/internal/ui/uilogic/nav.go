package uilogic

import (
	"github.com/StarmanMartin/ChemAssistent/go/internal/detailslogic"
)

// MaxDetailItems is how many short cards the panel shows; MaxPreviews the cached preview images.
const (
	MaxDetailItems = 20
	MaxPreviews    = 100
	MaxImageHeight = 300
	EmptyHint      = "Select elements or collections in the Explorer to see their details here."
)

// DetailTarget is the item whose detail view ShowItems opens at once: the only selected element; nil for
// no selection, several items or a collection.
func DetailTarget(items []Item) *Item {
	if len(items) == 1 && items[0].Kind == KindElement && items[0].Type != "" && items[0].ID != nil {
		it := items[0]
		return &it
	}
	return nil
}

// CacheKey is the key of the panel's view-model cache.
type CacheKey struct {
	Type      string
	ID        int64
	UpdatedAt string
}

// KeyOf is the item's cache key.
func KeyOf(item Item) CacheKey {
	var id int64
	if item.ID != nil {
		id = *item.ID
	}
	return CacheKey{item.Type, id, item.UpdatedAt}
}

// TrailEntry is a view left through a target: the item, whether it came from the cards, its title.
type TrailEntry struct {
	Item  Item
	Back  bool
	Title string
}

// Nav is the Details panel's navigation state (details_view.py): the selection, the cache, the trail of
// views left through a target and the counter that drops late answers.
type Nav struct {
	Items        []Item
	Counter      int
	Cache        map[CacheKey]*Model
	Trail        []TrailEntry
	CurrentTitle string
	Current      *Item
	CurrentBack  bool
}

// NewNav makes an empty state.
func NewNav() *Nav { return &Nav{Cache: map[CacheKey]*Model{}} }

// SetItems is show_items(): the selection changed.
func (n *Nav) SetItems(items []Item) {
	n.Items = append([]Item(nil), items...)
	n.Trail = nil
}

// ShowCards is _show_cards(): a new view, the trail ends.
func (n *Nav) ShowCards() int {
	n.Counter++
	n.Trail = nil
	return n.Counter
}

// Open starts loading item's detail view: it returns the request number and the cached model (nil: ask
// the ELN). refresh drops the cached one first.
func (n *Nav) Open(item Item, refresh bool) (number int, cached *Model) {
	n.Counter++
	key := KeyOf(item)
	if refresh {
		delete(n.Cache, key)
	}
	return n.Counter, n.Cache[key]
}

// Fresh reports whether an answer for request `number` is still wanted.
func (n *Nav) Fresh(number int) bool { return number == n.Counter }

// Store caches a model.
func (n *Nav) Store(item Item, model *Model) { n.Cache[KeyOf(item)] = model }

// BackLabel is the back button's text (shortened to 40) and its tooltip.
func (n *Nav) BackLabel() (label, tooltip string) {
	tooltip = "All selected"
	if len(n.Trail) > 0 {
		tooltip = n.Trail[len(n.Trail)-1].Title
	}
	r := []rune(tooltip)
	label = tooltip
	if len(r) > 40 {
		label = string(r[:39]) + "…"
	}
	return label, tooltip
}

// GoBack is _go_back(): the item to open again (ok) or, without a trail, back to the cards.
func (n *Nav) GoBack() (item Item, back bool, ok bool) {
	if len(n.Trail) == 0 {
		return Item{}, false, false
	}
	last := n.Trail[len(n.Trail)-1]
	n.Trail = n.Trail[:len(n.Trail)-1]
	return last.Item, last.Back, true
}

// LinkItem is the item open_target() opens: the target in the collection the trail started from, with
// the label of the row. Nothing when the current view or the target is unknown.
func (n *Nav) LinkItem(target Target, label string) (Item, bool) {
	current := n.Current
	if current == nil || target.Type == "" {
		return Item{}, false
	}
	title := n.CurrentTitle
	if title == "" {
		title = current.Label
	}
	n.Trail = append(n.Trail, TrailEntry{Item: *current, Back: n.CurrentBack, Title: title})
	id := target.ID
	inherited := detailslogic.InheritCollection(toLogic(*current))
	if label == "" {
		label = replaceUnderscores(target.Type) + " " + itoa(target.ID)
	}
	return Item{Kind: KindElement, Type: target.Type, ID: &id, CollectionID: current.CollectionID, Linked: true,
		Collection: inherited.Collection, Shared: inherited.Shared, Label: label}, true
}

// Rendered records the view that is shown (the trail's next entry).
func (n *Nav) Rendered(item Item, title string, back bool) {
	it := item
	n.Current, n.CurrentBack = &it, back
	n.CurrentTitle = title
}

// ShowsBack reports whether a back button is wanted.
func (n *Nav) ShowsBack(back bool) bool { return back || len(n.Trail) > 0 }

func toLogic(item Item) detailslogic.Item {
	var id any
	if item.ID != nil {
		id = *item.ID
	}
	var collectionID any
	if item.CollectionID != nil {
		collectionID = *item.CollectionID
	}
	return detailslogic.Item{Type: item.Type, ID: id, ShortLabel: item.ShortLabel, Name: item.Name, Text: item.Text,
		Collection: item.Collection, Shared: item.Shared, CollectionID: collectionID}
}

// LogicItem converts to the detailslogic item (mentions, paths).
func LogicItem(item Item) detailslogic.Item { return toLogic(item) }

// LinkedText is the "Mention in message" text of a view opened from a link (the item's own text wins).
func LinkedText(item Item, model *Model) string {
	if item.Text != "" || !item.Linked {
		return item.Text
	}
	return detailslogic.LinkedMention(toLogic(item), detailslogic.Model{Title: model.Title, Subtitle: model.Subtitle,
		ShortLabel: model.ShortLabel, Name: model.Name})
}

func replaceUnderscores(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r == '_' {
			out[i] = ' '
		}
	}
	return string(out)
}

func itoa(n int64) string { return strconvFormat(n) }
