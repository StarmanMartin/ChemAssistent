package ui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// Port of model_picker.py: a model chooser that stays usable with hundreds of models.

// nonChat matches model ids that are no chat models with tool calls (embeddings, image, video, music
// and speech generation, realtime audio); "Only chat models" hides them.
var nonChat = regexp.MustCompile(`(?i)embed|tts|imagen|image|veo|lyria|aqa|audio|live|whisper|transcri|dall-e|moderation|rerank`)

// Heights of the list: at most MaxListHeight and no more than the window has room for (a GTK 3
// popover cannot leave its window), but at least MinListHeight. PopoverExtraHeight is what the popover
// needs besides the list.
const (
	MaxListHeight      = 420
	MinListHeight      = 120
	PopoverExtraHeight = 190
)

// MatchesQuery: every word of query occurs in text (case-insensitive), in any order.
func MatchesQuery(text, query string) bool {
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// IsChatModel is false for the ids "Only chat models" hides.
func IsChatModel(model string) bool { return !nonChat.MatchString(model) }

type modelRow struct {
	row   *gtk.ListBoxRow
	model string
	text  string
	check *gtk.Image
}

// ModelList is the search field, "Only chat models" and the scrolled list of models. onChosen(model)
// runs on a click, or on Enter in the search field for the first match; name(model) is the shown text.
type ModelList struct {
	*gtk.Box
	onChosen func(model string)
	name     func(model string) string
	empty    string
	current  string
	rows     []*modelRow
	byRow    map[uintptr]*modelRow

	search      *gtk.SearchEntry
	chatOnly    *gtk.CheckButton
	list        *gtk.ListBox
	placeholder *gtk.Label
	scroller    *gtk.ScrolledWindow
	count       *gtk.Label
	// Popover is the popover this list sits in (set by the owner; Fit opens it above or below).
	Popover *gtk.Popover
}

// NewModelList builds the list; name nil = the id itself, empty "" = "No models loaded.".
func NewModelList(onChosen func(model string), name func(string) string, empty string) *ModelList {
	if name == nil {
		name = func(m string) string { return m }
	}
	if empty == "" {
		empty = "No models loaded."
	}
	box := newBox(gtk.ORIENTATION_VERTICAL, 6)
	m := &ModelList{Box: box, onChosen: onChosen, name: name, empty: empty, byRow: map[uintptr]*modelRow{}}

	m.search, _ = gtk.SearchEntryNew()
	m.search.SetPlaceholderText("Search models")
	m.search.Connect("search-changed", func() { m.refilter() })
	m.search.Connect("activate", func() { m.chooseFirst() })
	m.search.Connect("key-press-event", func(_ *gtk.SearchEntry, ev *gdk.Event) bool {
		if gdk.EventKeyNewFromEvent(ev).KeyVal() == gdk.KEY_Down {
			if row := m.firstVisible(); row != nil {
				row.row.GrabFocus()
				return true
			}
		}
		return false
	})
	box.PackStart(m.search, false, false, 0)

	m.chatOnly, _ = gtk.CheckButtonNewWithLabel("Only chat models")
	m.chatOnly.SetTooltipText("Hide embedding, image, video, audio and realtime models")
	m.chatOnly.SetActive(true)
	m.chatOnly.SetNoShowAll(true) // only when there is something to hide
	m.chatOnly.Connect("toggled", func() { m.refilter() })
	box.PackStart(m.chatOnly, false, false, 0)

	m.list, _ = gtk.ListBoxNew()
	m.list.SetSelectionMode(gtk.SELECTION_NONE)
	m.list.SetFilterFunc(func(row *gtk.ListBoxRow) bool {
		if r := m.byRow[row.Native()]; r != nil {
			return m.visible(r)
		}
		return true
	})
	m.list.Connect("row-activated", func(_ *gtk.ListBox, row *gtk.ListBoxRow) {
		if r := m.byRow[row.Native()]; r != nil && m.onChosen != nil {
			m.onChosen(r.model)
		}
	})
	m.placeholder, _ = gtk.LabelNew(empty)
	m.placeholder.SetMarginTop(12)
	m.placeholder.SetMarginBottom(12)
	m.placeholder.SetMarginStart(12)
	m.placeholder.SetMarginEnd(12)
	m.placeholder.SetLineWrap(true)
	m.placeholder.SetMaxWidthChars(40)
	addClass(m.placeholder, "dim-label")
	m.placeholder.Show()
	m.list.SetPlaceholder(m.placeholder)
	m.scroller, _ = gtk.ScrolledWindowNew(nil, nil)
	m.scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	m.scroller.SetPropagateNaturalHeight(true)
	m.scroller.SetMinContentWidth(300)
	m.scroller.SetMaxContentHeight(MaxListHeight)
	m.scroller.SetShadowType(gtk.SHADOW_IN)
	m.scroller.Add(m.list)
	box.PackStart(m.scroller, true, true, 0)

	m.count, _ = gtk.LabelNew("")
	m.count.SetXAlign(0)
	addClass(m.count, "dim-label")
	box.PackStart(m.count, false, false, 0)
	return m
}

// SetModels shows models (and current, also when it is not among them).
func (m *ModelList) SetModels(models []string, current string) {
	for _, r := range m.rows {
		delete(m.byRow, r.row.Native())
		m.list.Remove(r.row)
	}
	m.current = current
	set := map[string]bool{}
	for _, model := range models {
		set[model] = true
	}
	if current != "" {
		set[current] = true
	}
	listed := make([]string, 0, len(set))
	for model := range set {
		listed = append(listed, model)
	}
	sort.Slice(listed, func(i, j int) bool {
		a, b := strings.ToLower(listed[i]), strings.ToLower(listed[j])
		if a != b {
			return a < b
		}
		return listed[i] < listed[j]
	})
	m.rows = nil
	hidable := false
	for _, model := range listed {
		r := m.newRow(model)
		m.rows = append(m.rows, r)
		m.byRow[r.row.Native()] = r
		m.list.Add(r.row)
		hidable = hidable || !IsChatModel(model)
	}
	m.chatOnly.SetVisible(hidable)
	m.markCurrent()
	m.refilter()
}

func (m *ModelList) newRow(model string) *modelRow {
	r := &modelRow{model: model, text: m.name(model)}
	r.row, _ = gtk.ListBoxRowNew()
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	box.SetMarginStart(6)
	box.SetMarginEnd(6)
	box.SetMarginTop(4)
	box.SetMarginBottom(4)
	r.check = icon("object-select-symbolic")
	r.check.SetNoShowAll(true)
	box.PackStart(r.check, false, false, 0)
	l, _ := gtk.LabelNew(r.text)
	l.SetXAlign(0)
	box.PackStart(l, true, true, 0)
	r.row.Add(box)
	r.row.ShowAll()
	return r
}

// SetCurrent marks another model as the current one.
func (m *ModelList) SetCurrent(current string) {
	m.current = current
	m.markCurrent()
	m.refilter()
}

// Prepare runs before the popover opens below/above anchor: empty search, focus in the search field,
// and a list height that fits the window.
func (m *ModelList) Prepare(anchor gtk.IWidget) {
	m.search.SetText("")
	m.Fit(anchor)
	glib.IdleAdd(func() bool { m.search.GrabFocus(); return false })
}

// Fit opens the popover on the side of anchor with more room, with a list that fits there (else GTK
// puts it beside the anchor, or cuts it off).
func (m *ModelList) Fit(anchor gtk.IWidget) {
	w := anchor.ToWidget()
	top, err := w.GetToplevel()
	if err != nil {
		return
	}
	_, y, err := w.TranslateCoordinates(top, 0, 0)
	if err != nil {
		return
	}
	above := y
	below := top.ToWidget().GetAllocatedHeight() - above - w.GetAllocatedHeight()
	room := max(above, below) - PopoverExtraHeight
	m.scroller.SetMaxContentHeight(max(MinListHeight, min(MaxListHeight, room)))
	if m.Popover != nil {
		if below >= above {
			m.Popover.SetPosition(gtk.POS_BOTTOM)
		} else {
			m.Popover.SetPosition(gtk.POS_TOP)
		}
	}
}

func (m *ModelList) searchText() string {
	t, _ := m.search.GetText()
	return t
}

func (m *ModelList) visible(r *modelRow) bool {
	text := r.model + " " + r.text
	if r.model == m.current {
		return MatchesQuery(text, m.searchText())
	}
	if m.chatOnly.GetVisible() && m.chatOnly.GetActive() && !IsChatModel(r.model) {
		return false
	}
	return MatchesQuery(text, m.searchText())
}

func (m *ModelList) refilter() {
	m.list.InvalidateFilter()
	shown := 0
	for _, r := range m.rows {
		if m.visible(r) {
			shown++
		}
	}
	if len(m.rows) > 0 {
		m.placeholder.SetText("No model matches.")
	} else {
		m.placeholder.SetText(m.empty)
	}
	plural := "s"
	if len(m.rows) == 1 {
		plural = ""
	}
	total := fmt.Sprintf("%d model%s", len(m.rows), plural)
	if shown == len(m.rows) {
		m.count.SetText(total)
	} else {
		m.count.SetText(fmt.Sprintf("%d of %s", shown, total))
	}
	m.count.SetVisible(len(m.rows) > 0)
}

func (m *ModelList) markCurrent() {
	for _, r := range m.rows {
		r.check.SetVisible(r.model == m.current)
	}
}

func (m *ModelList) firstVisible() *modelRow {
	for _, r := range m.rows {
		if m.visible(r) {
			return r
		}
	}
	return nil
}

func (m *ModelList) chooseFirst() {
	if r := m.firstVisible(); r != nil && m.onChosen != nil {
		m.onChosen(r.model)
	}
}

// Rows is the number of rows (tests).
func (m *ModelList) Rows() int { return len(m.rows) }

// VisibleModels are the models the filter shows now, in order (tests).
func (m *ModelList) VisibleModels() []string {
	var out []string
	for _, r := range m.rows {
		if m.visible(r) {
			out = append(out, r.model)
		}
	}
	return out
}

// SetQuery types into the search field (tests, the settings' model field later).
func (m *ModelList) SetQuery(text string) { m.search.SetText(text); m.refilter() }

// ChooseFirst is Enter in the search field.
func (m *ModelList) ChooseFirst() { m.chooseFirst() }
