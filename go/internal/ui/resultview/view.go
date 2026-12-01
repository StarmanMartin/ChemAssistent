package resultview

import (
	"strconv"
	"strings"
)

// The numbers of app.py.
const (
	MaxTableColumns = 12  // MAX_TABLE_COLUMNS
	MaxCellChars    = 120 // MAX_CELL_CHARS
	MaxImageWidth   = 720 // MAX_IMAGE_WIDTH
	MaxTextChars    = 100000
	MaxTableRows    = 14 // the table grows to this many rows (plus the header), then scrolls
)

// IsSpace is Python's str.isspace for one character.
func IsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x1c, 0x1d, 0x1e, 0x1f, 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// Fields is Python's str.split().
func Fields(s string) []string { return strings.FieldsFunc(s, IsSpace) }

// Strip is str.strip(); RStrip str.rstrip().
func Strip(s string) string  { return strings.TrimFunc(s, IsSpace) }
func RStrip(s string) string { return strings.TrimRightFunc(s, IsSpace) }

// Clip is agent.clip: text longer than limit characters is cut with a note.
func Clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "\n... (" + strconv.Itoa(len(runes)-limit) + " more characters not shown)"
}

// CellText is app.py's cell_text: one table cell (whitespace collapsed, at most 120 characters).
func CellText(v Value) string {
	var text string
	switch v.Kind {
	case Null:
		return ""
	case String:
		text = v.Str
	default:
		text = Dumps(v, 0)
	}
	text = strings.Join(Fields(text), " ")
	if r := []rune(text); len(r) > MaxCellChars {
		return string(r[:MaxCellChars-1]) + "…"
	}
	return text
}

// ViewKind says which widget a result gets.
type ViewKind uint8

const (
	// KindText is a selectable text block (everything that is no table).
	KindText ViewKind = iota
	// KindTable is a sortable table; with URLs the rows open their link on a click.
	KindTable
	// KindSections is one part per entry of a dict with nested values.
	KindSections
)

// Part is one entry of KindSections: a title ("" for the first part, the entry's scalars) and
// its view.
type Part struct {
	Title string
	View  *View
}

// View is the model of one result_widget.
type View struct {
	Kind    ViewKind
	Columns []string
	Rows    [][]string
	URLs    []string // per row, "" without a link; len(URLs) == len(Rows) for a table
	HasURLs bool     // some row has a link: the table gets the link icon column and the tooltip
	Text    string
	Parts   []Part
}

func isContainer(v Value) bool { return v.Kind == Array || v.Kind == Object }

func nonEmptyContainer(v Value) bool { return isContainer(v) && len(v.Items) > 0 }

// Build is app.py's result_widget: a table for lists of dicts and for dicts, one section per entry
// for dicts with nested values, a column for lists of scalars, text for everything else.
func Build(v Value) View {
	if url, ok := v.Get("url"); v.Kind == Object && ok && url.Kind == String {
		v = Value{Kind: Array, Items: []Value{v}} // a single element: one clickable row
	}
	if v.Kind == Array && len(v.Items) > 0 && allObjects(v.Items) {
		var columns []string
		for _, item := range v.Items {
			for _, key := range item.Keys {
				if key != "url" && !has(columns, key) && len(columns) < MaxTableColumns {
					columns = append(columns, key)
				}
			}
		}
		view := View{Kind: KindTable, Columns: columns}
		for _, item := range v.Items {
			row := make([]string, len(columns))
			for i, key := range columns {
				if cell, ok := item.Get(key); ok {
					row[i] = CellText(cell)
				}
			}
			url := ""
			if u, ok := item.Get("url"); ok && u.Kind == String {
				url = u.Str
			}
			view.Rows = append(view.Rows, row)
			view.URLs = append(view.URLs, url)
			view.HasURLs = view.HasURLs || url != ""
		}
		return view
	}
	if v.Kind == Object && anyNested(v) {
		// e.g. {"samples": [...], "reactions": [...]}: one section per entry
		view := View{Kind: KindSections}
		scalars := Value{Kind: Object}
		for i, item := range v.Items {
			if !nonEmptyContainer(item) {
				scalars.Keys = append(scalars.Keys, v.Keys[i])
				scalars.Items = append(scalars.Items, item)
			}
		}
		if len(scalars.Items) > 0 {
			sub := Build(scalars)
			view.Parts = append(view.Parts, Part{View: &sub})
		}
		for i, item := range v.Items {
			if nonEmptyContainer(item) {
				sub := Build(item)
				view.Parts = append(view.Parts, Part{Title: v.Keys[i], View: &sub})
			}
		}
		return view
	}
	if v.Kind == Object && len(v.Items) > 0 {
		view := View{Kind: KindTable, Columns: []string{"Key", "Value"}}
		for i, item := range v.Items {
			view.Rows = append(view.Rows, []string{v.Keys[i], CellText(item)})
			view.URLs = append(view.URLs, "")
		}
		return view
	}
	if v.Kind == Array && len(v.Items) > 0 && noContainers(v.Items) {
		view := View{Kind: KindTable, Columns: []string{"Value"}}
		for _, item := range v.Items {
			view.Rows = append(view.Rows, []string{CellText(item)})
			view.URLs = append(view.URLs, "")
		}
		return view
	}
	text := v.Str
	if v.Kind != String {
		text = Dumps(v, 2)
	}
	return View{Kind: KindText, Text: Clip(text, MaxTextChars)}
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func allObjects(items []Value) bool {
	for _, item := range items {
		if item.Kind != Object {
			return false
		}
	}
	return true
}

func anyNested(v Value) bool {
	for _, item := range v.Items {
		if nonEmptyContainer(item) {
			return true
		}
	}
	return false
}

func noContainers(items []Value) bool {
	for _, item := range items {
		if isContainer(item) {
			return false
		}
	}
	return true
}

// Event is one step of Flatten.
type Event struct {
	Kind    string // "table", "text", "title"
	Columns []string
	Rows    [][]string
	URLs    []string
	Text    string
}

// Flatten lists the widgets in the order result_widget makes them: tables and texts, and the
// titles of sections (what tests compare with Python).
func (v View) Flatten() []Event {
	switch v.Kind {
	case KindTable:
		urls := v.URLs
		if !v.HasURLs {
			urls = make([]string, len(v.Rows))
		}
		return []Event{{Kind: "table", Columns: v.Columns, Rows: v.Rows, URLs: urls}}
	case KindSections:
		var out []Event
		for _, p := range v.Parts {
			if p.Title != "" {
				out = append(out, Event{Kind: "title", Text: p.Title})
			}
			out = append(out, p.View.Flatten()...)
		}
		return out
	}
	return []Event{{Kind: "text", Text: v.Text}}
}
