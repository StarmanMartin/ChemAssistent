package uilogic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// Model is a Details view model (views.Model) read into typed fields.
type Model struct {
	Type        string
	Title       string
	Subtitle    string
	URL         string
	UpdatedAt   string
	Image       *Image
	Sections    []Section
	Notes       []string
	ShortLabel  *string
	Name        *string
	Unsupported bool
}

// Image is a view model's image (SVG text, or base64 with Encoding "base64").
type Image struct {
	Mime     string `json:"mime"`
	Data     string `json:"data"`
	Encoding string `json:"encoding"`
}

// FieldRow is a (label, value, unit) row.
type FieldRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Unit  string `json:"unit"`
}

// Text is "value unit" (empty parts left out).
func (r FieldRow) Text() string {
	var parts []string
	for _, p := range []string{r.Value, r.Unit} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " ")
}

// Target is a table row's link to another element.
type Target struct {
	Type string
	ID   int64
}

// Section is one section: Kind "fields" (Fields), "table" (Columns, Cells, Targets), "text" (Text,
// Markup), "image" (Image) or "analyses" (Analyses).
type Section struct {
	Title    string
	Kind     string
	Fields   []FieldRow
	Columns  []string
	Cells    [][]string
	Targets  []*Target // one per row, nil = none
	Text     string
	Markup   string
	Image    *Image
	Analyses []Analysis
}

// Analysis is an entry of the analyses section.
type Analysis struct {
	ID                int64
	HasID             bool
	Name, Kind, State string
	Text, Markup      string
	Preview           bool
	PreviewAttachment int64 // 0 = none
	Datasets          []Dataset
}

// Dataset is one dataset of an analysis.
type Dataset struct {
	ID         int64
	Name       string
	Instrument string
	Rows       []FieldRow
	Files      []File
}

// File is an attachment of a dataset. Size < 0: unknown.
type File struct {
	ID    int64
	Name  string
	Size  int64
	Mime  string
	Thumb bool
}

// Title is the expander's label: "name · kind · status".
func (a Analysis) Title() string {
	var parts []string
	for _, p := range []string{a.Name, a.Kind, a.State} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil && f == math.Trunc(f) {
			return int64(f), true
		}
	case float64:
		return int64(n), n == math.Trunc(n)
	case int:
		return int64(n), true
	case int64:
		return n, true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func str(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	case json.Number:
		return s.String()
	case bool:
		if s {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(v)
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }

func list(v any) []any { l, _ := v.([]any); return l }

func image(v any) *Image {
	m := obj(v)
	if m == nil {
		return nil
	}
	return &Image{Mime: str(m["mime"]), Data: str(m["data"]), Encoding: str(m["encoding"])}
}

func fieldRows(v any) []FieldRow {
	var rows []FieldRow
	for _, item := range list(v) {
		if m := obj(item); m != nil {
			rows = append(rows, FieldRow{Label: str(m["label"]), Value: str(m["value"]), Unit: str(m["unit"])})
		}
	}
	return rows
}

// ParseModel reads a view model (views.Model, or its JSON decoded into maps).
func ParseModel(model views.Model) (*Model, error) {
	raw, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	out := &Model{Type: str(m["type"]), Title: str(m["title"]), Subtitle: str(m["subtitle"]), URL: str(m["url"]),
		UpdatedAt: str(m["updated_at"]), Image: image(m["image"])}
	if u, ok := m["unsupported"].(bool); ok {
		out.Unsupported = u
	}
	if s, ok := m["short_label"]; ok && s != nil {
		v := str(s)
		out.ShortLabel = &v
	}
	if s, ok := m["name"]; ok && s != nil {
		v := str(s)
		out.Name = &v
	}
	for _, n := range list(m["notes"]) {
		out.Notes = append(out.Notes, str(n))
	}
	for _, item := range list(m["sections"]) {
		if sm := obj(item); sm != nil {
			out.Sections = append(out.Sections, parseSection(sm))
		}
	}
	return out, nil
}

func parseSection(m map[string]any) Section {
	s := Section{Title: str(m["title"]), Kind: str(m["kind"])}
	switch s.Kind {
	case "analyses":
		for _, a := range list(m["analyses"]) {
			if am := obj(a); am != nil {
				s.Analyses = append(s.Analyses, parseAnalysis(am))
			}
		}
	case "text":
		s.Text, s.Markup = str(m["text"]), str(m["markup"])
	case "image":
		s.Image = image(m["image"])
	case "table":
		for _, c := range list(m["columns"]) {
			s.Columns = append(s.Columns, str(c))
		}
		for _, row := range list(m["rows"]) {
			var cells []string
			for _, cell := range list(row) {
				cells = append(cells, str(cell))
			}
			s.Cells = append(s.Cells, cells)
		}
		for _, t := range list(m["targets"]) {
			var target *Target
			if tm := obj(t); tm != nil {
				if id, ok := asInt64(tm["id"]); ok && str(tm["type"]) != "" {
					target = &Target{Type: str(tm["type"]), ID: id}
				}
			}
			s.Targets = append(s.Targets, target)
		}
	default: // fields
		s.Fields = fieldRows(m["rows"])
	}
	return s
}

func parseAnalysis(m map[string]any) Analysis {
	a := Analysis{Name: str(m["name"]), Kind: str(m["kind"]), State: str(m["status"]), Text: str(m["text"]), Markup: str(m["markup"])}
	a.ID, a.HasID = asInt64(m["id"])
	if p, ok := m["preview"].(bool); ok {
		a.Preview = p
	}
	if id, ok := asInt64(m["preview_attachment"]); ok {
		a.PreviewAttachment = id
	}
	for _, d := range list(m["datasets"]) {
		dm := obj(d)
		if dm == nil {
			continue
		}
		ds := Dataset{Name: str(dm["name"]), Instrument: str(dm["instrument"]), Rows: fieldRows(dm["rows"])}
		ds.ID, _ = asInt64(dm["id"])
		for _, f := range list(dm["files"]) {
			fm := obj(f)
			if fm == nil {
				continue
			}
			file := File{Name: str(fm["name"]), Mime: str(fm["mime"]), Size: -1}
			file.ID, _ = asInt64(fm["id"])
			if size, ok := asInt64(fm["size"]); ok && fm["size"] != nil {
				file.Size = size
			}
			if t, ok := fm["thumb"].(bool); ok {
				file.Thumb = t
			}
			ds.Files = append(ds.Files, file)
		}
		a.Datasets = append(a.Datasets, ds)
	}
	return a
}

func strconvFormat(n int64) string { return strconv.FormatInt(n, 10) }
