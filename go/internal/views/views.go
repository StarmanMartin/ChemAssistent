// Package views turns the raw JSON of a Chemotion element into the view model
// of the Details panel (port of element_views.py, element_types.py and
// element_generic.py; standard library plus pyfmt only, no network, no GUI).
//
// A model is a plain JSON-ready map with exactly the keys of the Python model:
//
//	{"type", "id", "updated_at", "title", "subtitle", "url", "image": Image | nil,
//	 "sections": [Section], "notes": [string], "short_label", "name"}
//
// A Section is {"title", "kind": "fields", "rows": [{"label","value","unit"}]}
// | {"title","kind":"table","columns","rows","targets"?} | {"title","kind":"text","text","markup"?}
// | {"title","kind":"image","image"} | {"title","kind":"analyses","analyses":[...]}.
// Every value is a string already formatted; empty values and sections are
// left out. A type without an adapter whose JSON carries layers is a generic
// element; any other gives Stub.
//
// The raw JSON should come from ParseJSON (key order and int/float kept); data
// decoded with encoding/json works too, with two differences: key order is
// the sorted one and a whole float counts as an int.
package views

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Limits shared with element_views.
const (
	MaxImageBytes    = 2_000_000
	MaxPreviewBytes  = 5_000_000
	MaxDownloadBytes = 50_000_000
	ImageMIME        = "image/svg+xml"
	MWDigits         = 6
	ImageTooLarge    = "The structure image is larger than 2 MB and is not shown."
)

// Model is a view model, Section one of its sections.
type (
	Model   = map[string]any
	Section = map[string]any
	Target  = map[string]any
)

// Image is a loaded image: SVG text, or base64 PNG/JPEG/GIF with Encoding "base64".
type Image struct {
	Mime     string `json:"mime"`
	Data     string `json:"data"`
	Encoding string `json:"encoding,omitempty"`
}

// SVG is an Image of SVG text.
func SVG(text string) Image { return Image{Mime: ImageMIME, Data: text} }

// Row is one (label, value, unit) of a fields section; Value may be any JSON value.
type Row struct {
	Label string
	Value any
	Unit  string
}

// R makes a Row.
func R(label string, value any, unit ...string) Row {
	row := Row{Label: label, Value: value}
	if len(unit) > 0 {
		row.Unit = unit[0]
	}
	return row
}

// Adapter makes the view model of one element type from its raw JSON, the
// loaded images and the element's web link.
type Adapter func(data map[string]any, images map[string]Image, url string) Model

type refsFunc func(data map[string]any) map[string]string

var (
	adapters   = map[string]Adapter{}
	imageRefs  = map[string]refsFunc{}
	imageNames = map[string]string{"sample": "structure", "reaction": "scheme"}
)

func init() {
	adapters["sample"] = func(data map[string]any, images map[string]Image, url string) Model {
		return SampleView(data, imagePtr(images, "image"), url)
	}
	imageRefs["sample"] = sampleImages
	adapters["reaction"] = ReactionView
	imageRefs["reaction"] = reactionImages
	adapters["research_plan"] = ResearchPlanView
	imageRefs["research_plan"] = researchPlanImageRefs
	adapters["wellplate"] = WellplateView
	adapters["screen"] = ScreenView
	adapters["cell_line"] = CellLineView
	adapters["device_description"] = DeviceDescriptionView
	adapters["sequence_based_macromolecule_sample"] = SBMMSampleView
}

func imagePtr(images map[string]Image, key string) *Image {
	if image, ok := images[key]; ok {
		return &image
	}
	return nil
}

// Supported reports whether a type has an adapter of its own.
func Supported(typ string) bool { _, ok := adapters[typ]; return ok }

// SupportedTypes lists the types with an adapter, sorted.
func SupportedTypes() []string {
	types := make([]string, 0, len(adapters))
	for typ := range adapters {
		types = append(types, typ)
	}
	sort.Strings(types)
	return types
}

// RawAdapter calls the adapter of a type directly (no segments, analyses,
// short_label/name); false when there is none.
func RawAdapter(typ string, data map[string]any, images map[string]Image, url string) (Model, bool) {
	adapter, ok := adapters[typ]
	if !ok {
		return nil, false
	}
	return adapter(data, images, url), true
}

// ImageRefs names the server paths to load for an element ({key: "/images/..."});
// the loaded images come back to View as images[key]. Types without images, and
// generic elements, give an empty map.
func ImageRefs(typ string, data map[string]any) map[string]string {
	if refs, ok := imageRefs[typ]; ok {
		return refs(data)
	}
	return map[string]string{}
}

// Stub is the model of a type that cannot be shown.
func Stub(typ string, data map[string]any) Model {
	return Model{"type": typ, "id": plain(get(data, "id")), "unsupported": true}
}

func hasLayers(data map[string]any) bool {
	return isDict(dict(get(data, "properties"))["layers"])
}

// View is the view model of one element from its raw JSON: its adapter, the
// generic view for a type without one whose JSON has layers, else Stub; then
// the element's generic segments and its analyses are appended and
// short_label/name are set for the mention of a view opened from a link.
func View(typ string, data map[string]any, images map[string]Image, url string) Model {
	adapter, ok := adapters[typ]
	if !ok {
		if data != nil && hasLayers(data) {
			adapter = func(d map[string]any, im map[string]Image, u string) Model { return GenericView(d, im, u, nil) }
		} else {
			return Stub(typ, data)
		}
	}
	model := adapter(data, images, url)
	if data != nil && truthy(data["segments"]) {
		if extra := SegmentSections(data); len(extra) > 0 {
			model["sections"] = append(append([]Section{}, sectionsOf(model)...), extra...)
		}
	}
	if data != nil && isDict(data["container"]) {
		if analyses := AnalysesSection(data); analyses != nil {
			model["sections"] = append(append([]Section{}, sectionsOf(model)...), analyses)
		}
	}
	if data != nil {
		if _, ok := model["short_label"]; !ok {
			model["short_label"] = strOr(data["short_label"])
		}
		if _, ok := model["name"]; !ok {
			model["name"] = strOr(data["name"], model["title"])
		}
	}
	return model
}

func sectionsOf(model Model) []Section {
	sections, _ := model["sections"].([]Section)
	return sections
}

// -- numbers ---------------------------------------------------------------------

// FmtNumber is value with at most `digits` decimals and no trailing zeros ("" for
// nil, bool and ""; integers stay as they are; text that is no number is kept).
func FmtNumber(value any, digits int) string {
	switch x := value.(type) {
	case nil, bool:
		return ""
	case string:
		text := pyStrip(x)
		if text == "" {
			return ""
		}
		f, ok := pyFloat(text)
		if !ok {
			return text
		}
		if body := strings.TrimLeft(text, "+-"); body != "" && len(text)-len(body) <= 1 && allDigits(body) {
			return normInt(strings.TrimPrefix(text, "+"))
		}
		return fmtFloat(f, digits)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return fmtFloat(x, digits)
	case json.Number:
		if !strings.ContainsAny(string(x), ".eE") {
			return normInt(string(x))
		}
		f, ok := pyFloat(string(x))
		if !ok {
			return string(x)
		}
		return fmtFloat(f, digits)
	}
	return str(value)
}

func allDigits(text string) bool {
	for i := 0; i < len(text); i++ {
		if !isDigit(text[i]) {
			return false
		}
	}
	return text != ""
}

func normInt(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(strings.TrimPrefix(s, "-"), "0")
	switch {
	case s == "":
		return "0"
	case neg:
		return "-" + s
	}
	return s
}

func fmtFloat(f float64, digits int) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	if digits < 0 {
		digits = 0
	}
	text := strconv.FormatFloat(f, 'f', digits, 64)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" || text == "" {
		return "0"
	}
	return text
}

// text is element_views._text.
func textOf(value any) string {
	switch x := value.(type) {
	case nil, bool:
		return ""
	case string:
		return pyStrip(x)
	}
	if _, isNum, _ := numberKind(value); isNum {
		return FmtNumber(value, MWDigits)
	}
	return pyStrip(str(value))
}

// -- builders ----------------------------------------------------------------------

func rowOf(row Row) map[string]any {
	var text string
	if s, ok := row.Value.(string); ok {
		text = pyStrip(s)
	} else {
		text = textOf(row.Value)
	}
	if text == "" {
		return nil
	}
	return map[string]any{"label": row.Label, "value": text, "unit": row.Unit}
}

// Fields is a "fields" section; empty values are dropped, nil when nothing is left.
func Fields(title string, rows []Row) Section {
	made := []map[string]any{}
	for _, row := range rows {
		if made1 := rowOf(row); made1 != nil {
			made = append(made, made1)
		}
	}
	if len(made) == 0 {
		return nil
	}
	return Section{"title": title, "kind": "fields", "rows": made}
}

// Table is a "table" section; cells become text, rows without any text are
// dropped (with their target). targets = one Target or nil per row.
func Table(title string, columns []string, rows [][]any, targets []Target) Section {
	kept := [][]string{}
	keptTargets := []Target{}
	hasTarget := false
	for index, row := range rows {
		cells := make([]string, len(row))
		nonEmpty := false
		for i, cell := range row {
			if s, ok := cell.(string); ok {
				cells[i] = s
			} else {
				cells[i] = textOf(cell)
			}
			if pyStrip(cells[i]) != "" {
				nonEmpty = true
			}
		}
		if nonEmpty {
			kept = append(kept, cells)
			var target Target
			if index < len(targets) {
				target = targets[index]
			}
			keptTargets = append(keptTargets, target)
			if len(target) > 0 {
				hasTarget = true
			}
		}
	}
	if len(kept) == 0 {
		return nil
	}
	section := Section{"title": title, "kind": "table", "columns": append([]string{}, columns...), "rows": kept}
	if hasTarget {
		section["targets"] = keptTargets
	}
	return section
}

// strRows makes the cells of Table from strings.
func strRows(rows [][]string) [][]any {
	out := make([][]any, len(rows))
	for i, row := range rows {
		out[i] = make([]any, len(row))
		for j, cell := range row {
			out[i][j] = cell
		}
	}
	return out
}

// Text is a "text" section from a Quill delta (also as JSON text) or a string.
func Text(title string, value any) Section {
	plain := DeltaText(value)
	if plain == "" {
		return nil
	}
	return Section{"title": title, "kind": "text", "text": plain, "markup": DeltaMarkup(value)}
}

// ImageSection is an "image" section (nil without data).
func ImageSection(title string, image *Image) Section {
	if image == nil || image.Data == "" {
		return nil
	}
	return Section{"title": title, "kind": "image", "image": *image}
}

func presentSections(sections ...Section) []Section {
	out := []Section{}
	for _, section := range sections {
		if section != nil {
			out = append(out, section)
		}
	}
	return out
}

// imageOrNil is the model's "image" value.
func imageOrNil(image *Image) any {
	if image == nil {
		return nil
	}
	return *image
}

// modelImage is element_views._image: nil (with a note) above MaxImageBytes.
func modelImage(image *Image, notes *[]string, name string) *Image {
	if image == nil || image.Data == "" {
		return nil
	}
	if len(image.Data) > MaxImageBytes {
		*notes = append(*notes, imageTooLarge(name))
		return nil
	}
	return image
}

func imageTooLarge(name string) string {
	return "The " + name + " image is larger than 2 MB and is not shown."
}

func userLabels(data map[string]any) string {
	var names []string
	for _, label := range list(get(data, "user_labels")) {
		if m := dict(label); m != nil {
			if name := get(m, "title"); truthy(name) {
				names = append(names, str(name))
			} else if name := get(m, "name"); truthy(name) {
				names = append(names, str(name))
			}
		}
	}
	return strings.Join(names, ", ")
}
