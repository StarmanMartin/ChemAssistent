package views

import (
	"fmt"
	"strings"
	"testing"
)

// Port of tests/test_element_generic.py (the live test through the real helper is round 2).

// obj is an object with its key order kept, like ParseJSON makes it.
func obj(pairs ...any) map[string]any {
	m := map[string]any{}
	keys := []string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		key := pairs[i].(string)
		if _, has := m[key]; !has {
			keys = append(keys, key)
		}
		m[key] = pairs[i+1]
	}
	m[OrderKey] = keys
	return m
}

func arr(items ...any) []any { return append([]any{}, items...) }

func field(kind, name string, value any, more ...any) map[string]any {
	f := obj("type", kind, "field", name, "label", strings.ToUpper(name), "position", 1, "value", value,
		"sub_fields", arr(), "text_sub_fields", arr())
	for i := 0; i+1 < len(more); i += 2 {
		f[more[i].(string)] = more[i+1]
		f[OrderKey] = append(f[OrderKey].([]string), more[i].(string))
	}
	return f
}

func title(key string) string {
	words := strings.Split(key, " ")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
		}
	}
	return strings.Join(words, " ")
}

func layer(key string, fields ...any) map[string]any {
	return obj("key", key, "label", title(key), "fields", arr(fields...))
}

func layerWith(l map[string]any, more ...any) map[string]any {
	for i := 0; i+1 < len(more); i += 2 {
		if _, has := l[more[i].(string)]; !has {
			l[OrderKey] = append(l[OrderKey].([]string), more[i].(string))
		}
		l[more[i].(string)] = more[i+1]
	}
	return l
}

// element is a generic element with the given layers (positions 10, 20, ...).
func element(options map[string]any, layers ...map[string]any) map[string]any {
	layerMap := obj()
	for n, l := range layers {
		entry := obj("position", float64(10*(n+1)), "wf_position", 0)
		for _, key := range l[OrderKey].([]string) {
			if _, has := entry[key]; !has {
				entry[OrderKey] = append(entry[OrderKey].([]string), key)
			}
			entry[key] = l[key]
		}
		layerMap[l["key"].(string)] = entry
		layerMap[OrderKey] = append(layerMap[OrderKey].([]string), l["key"].(string))
	}
	props := obj("layers", layerMap)
	if options != nil {
		props["select_options"] = options
		props[OrderKey] = append(props[OrderKey].([]string), "select_options")
	}
	return obj("id", 1, "type", "gen", "name", "Gen", "short_label", "G-1", "properties", props)
}

// oneRow is the (value, unit) a single field makes.
func oneRow(t *testing.T, kind string, value any, more ...any) [2]string {
	t.Helper()
	model := GenericView(element(nil, layer("l", field(kind, "f", value, more...))), nil, "", nil)
	if len(sectionsOfModel(model)) == 0 {
		return [2]string{}
	}
	return rows(t, model, "L")["F"]
}

func genericOf(data map[string]any) Model { return GenericView(data, nil, "", nil) }

func TestGenericDispatchAndSegmentsAreWired(t *testing.T) {
	// Python registers hooks (GENERIC_ADAPTER, SEGMENT_SECTIONS) and tests every import order; Go has
	// no registration: View dispatches itself.
	if Supported("gen") {
		t.Fatal("a generic type has no adapter of its own")
	}
	model := View("anything", element(nil, layer("l", field("text", "f", "x"))), nil, "")
	eq(t, model["type"], any("gen"))
	eq(t, rows(t, model, "L")["F"][0], "x")
	// segments reach every adapter (Python patches SEGMENT_SECTIONS): a sample and a reaction get them
	seg := parse(t, `{"id": 1, "klass_label": "Seg", "properties": {"layers": {"one": {"key": "one", "label": "L", "position": 1,
		"fields": [{"type": "text", "field": "a", "label": "a", "value": "1", "position": 1}]}}}}`)
	for _, typ := range []string{"sample", "reaction", "wellplate", "screen"} {
		model := View(typ, with(parse(t, `{"id": 5}`), "segments", arr(seg)), nil, "")
		titles := titles(model)
		eq(t, titles[len(titles)-1], "Seg · L")
	}
	model = View("sample", parse(t, `{"id": 5, "segments": []}`), nil, "")
	if hasSection(model, "Seg · L") {
		t.Fatal("no segments")
	}
}

func TestATypeWithoutAnAdapterAndWithoutLayersIsStillTheStub(t *testing.T) {
	jsonEq(t, View("vessel", parse(t, `{"id": 3, "name": "x"}`), nil, ""), `{"type": "vessel", "id": 3, "unsupported": true}`)
	jsonEq(t, View("vessel", parse(t, `{"id": 3, "properties": {}}`), nil, ""), `{"type": "vessel", "id": 3, "unsupported": true}`)
}

// -- recorded elements (ELN 4.0.1) -----------------------------------------------------

func TestRecordedTryoutV401(t *testing.T) {
	model := View("try", load(t, "generic_try_v401.json"), nil, "http://eln/x")
	eq(t, model["title"], any("Recorded Tryout"))
	eq(t, model["type"], any("try"))
	eq(t, model["url"], any("http://eln/x"))
	eq(t, model["subtitle"], any("Tryout · API-T7 · version 1.0"))
	equalStrings(t, titles(model), []string{"Nr. 1", "Nr. 1 · Table"})
	deepEq(t, rows(t, model, "Nr. 1"), map[string][2]string{"Name": {"Recorded tryout", ""}, "Group": {"TEST 12.5 note", ""}})
	table := section(t, model, "Nr. 1 · Table")
	equalStrings(t, tableColumns(table), []string{"Col 1", "Col 2"})
	equalRows(t, table["rows"].([][]string), []string{"a1", "b1"}, []string{"a2", ""})
	if _, has := table["targets"]; has || len(notes(model)) != 0 || model["image"] != nil {
		t.Fatal("no targets, notes, image")
	}
}

func TestRecordedWorkflowV401LeavesOutLayersWithoutFieldsAndControls(t *testing.T) {
	model := View("wrk", load(t, "generic_wrk_v401.json"), nil, "")
	if !strings.HasPrefix(model["subtitle"].(string), "Workflow · ") || !strings.HasSuffix(model["subtitle"].(string), "version 2.0") {
		t.Fatal(model["subtitle"])
	}
	equalStrings(t, titles(model), []string{"Nr 1"}) // "Fixed" has no fields, "Next" (wf-next) is a control
	deepEq(t, rows(t, model, "Nr 1"), map[string][2]string{"name_one": {"first", ""}})
}

func TestAnEmptyElementHasNoSections(t *testing.T) {
	data := load(t, "generic_try_v401.json")
	one := dict(dict(dict(data["properties"])["layers"])["one"])
	for _, entry := range one["fields"].([]any) {
		f := dict(entry)
		delete(f, "value")
		if f["type"] == "table" {
			f["sub_values"] = arr()
		}
		if f["type"] == "input-group" {
			for _, sub := range f["sub_fields"].([]any) {
				s := dict(sub)
				if s["type"] != "label" {
					s["value"] = ""
				}
			}
		}
	}
	model := View("try", data, nil, "")
	eq(t, len(sectionsOfModel(model)), 0)
	eq(t, model["title"], any("Recorded Tryout"))
}

func TestSegmentsOfASampleAreAppended(t *testing.T) {
	data := load(t, "sample_segments_v401.json")
	plain := View("sample", load(t, "sample_v401.json"), nil, "")
	model := View("sample", data, nil, "")
	equalStrings(t, titles(model), append(titles(plain), "ApiTester · One"))
	deepEq(t, rows(t, model, "ApiTester · One"), map[string][2]string{"Text": {"segment text", ""}})
	eq(t, model["title"], plain["title"])
	data["segments"] = arr()
	equalStrings(t, titles(View("sample", data, nil, "")), titles(plain))
}

// -- every field type (v312-style element) -------------------------------------------------

func everything(t *testing.T) Model {
	return View("rrr", load(t, "generic_all_types_v312.json"), nil, "http://eln/x")
}

func TestTheClassJSONOfChemotionapiIsWhatTheElementIsBuiltFrom(t *testing.T) {
	klass, built := load(t, "generic_class_v312.json"), load(t, "generic_all_types_v312.json")
	deepEq(t, built["element_klass"], klass)
	var types []string
	for _, f := range dict(dict(dict(klass["properties_release"])["layers"])["aaa"])["fields"].([]any) {
		types = append(types, str(dict(f)["type"]))
	}
	equalStrings(t, types, []string{"checkbox", "datetime", "datetime-range", "drag_element", "drag_molecule", "drag_sample",
		"formula-field", "input-group", "integer", "select", "system-defined", "table", "text", "text-formula", "textarea", "upload"})
	eq(t, load(t, "generic_segment_class_v312.json")["label"], any("eee"))
}

func TestAllFieldTypes(t *testing.T) {
	model := everything(t)
	eq(t, model["title"], any("Everything"))
	eq(t, model["subtitle"], any("zzz · ttt7 · version 0.2"))
	deepEq(t, rows(t, model, "bbb"), map[string][2]string{
		"a": {"Yes", ""}, "b": {"20/11/2024 09:30:00", ""},
		"c": {"20/11/2024 09:30:00 - 20/11/2024 11:30:00 (2 hour(s))", ""},
		"e": {"ethanol", ""},                                            // a molecule has no view: a plain row
		"g": {"21", ""},                                                 // i*3 with decimal 2
		"h": {"1 at foo 3.5 eV", ""}, "i": {"7", ""}, "j": {"Beta", ""}, // the label of the option, not its key
		"k": {"150", "rpm"}, "m": {"alpha", ""}, "n": {"alpha.t1.t2.", ""}, "o": {"line one\nline two", ""},
		"p": {"spectrum.pdf (NMR), notes.txt", ""}})
}

func TestLinkedElementsAreOneRowTablesWithATarget(t *testing.T) {
	model := everything(t)
	elementRow := section(t, model, "bbb · d")
	equalStrings(t, tableColumns(elementRow), []string{"Label", "Type"})
	equalRows(t, elementRow["rows"].([][]string), []string{"ttt1 Other element", "rrr"})
	jsonEq(t, elementRow["targets"], `[{"type": "rrr", "id": 5}]`) // an element opens as its own class
	sample := section(t, model, "bbb · f")
	equalRows(t, sample["rows"].([][]string), []string{"API-3 water", "sample"})
	jsonEq(t, sample["targets"], `[{"type": "sample", "id": 12}]`)
}

func TestATableFieldIsATableSection(t *testing.T) {
	table := section(t, everything(t), "bbb · l")
	equalStrings(t, tableColumns(table), []string{"Column 1", "Column 2", "Column 3", "Column 4", "Column 5"}) // the template has no names
	equalRows(t, table["rows"].([][]string), []string{"ethanol", "API-3 water", "Alpha", "2.5 U/L", "t1"}, []string{"", "", "Beta", "", "t2"})
	jsonEq(t, table["targets"], `[{"type": "sample", "id": 12}, null]`) // the empty third row is dropped
}

func TestUnknownTypesShowTheirRawValueAndEmptyValuesNothing(t *testing.T) {
	model := everything(t)
	equalStrings(t, titles(model), []string{"bbb", "bbb · d", "bbb · f", "bbb · l", "Later", "eee · Nr 1"})
	deepEq(t, rows(t, model, "Later"), map[string][2]string{"Widget": {`{"x": 1, "y": [2, 3]}`, ""}}) // the empty text field is left out
}

func TestTheSegmentOfTheElementFollowsThroughView(t *testing.T) {
	model := everything(t)
	order := titles(model)
	eq(t, order[len(order)-1], "eee · Nr 1")
	jsonEq(t, SegmentSections(load(t, "generic_all_types_v312.json")),
		`[{"title": "eee · Nr 1", "kind": "fields", "rows": [{"label": "a", "value": "segment value", "unit": ""}]}]`)
	order = titles(genericOf(load(t, "generic_all_types_v312.json"))) // no segments here
	eq(t, order[len(order)-1], "Later")
}

func TestEverySectionIsPlainData(t *testing.T) {
	jsonOf(t, View("rrr", load(t, "generic_all_types_v312.json"), nil, ""))
}

// -- single fields ----------------------------------------------------------------------------

func TestSingleFieldValues(t *testing.T) {
	for _, c := range []struct {
		kind  string
		value any
		want  [2]string
	}{
		{"text", "  hello ", [2]string{"hello", ""}}, {"textarea", "a\nb", [2]string{"a\nb", ""}},
		{"integer", 7.0, [2]string{"7", ""}}, {"integer", "7", [2]string{"7", ""}}, {"number", 2.50, [2]string{"2.5", ""}},
		{"date", "20/11/2024", [2]string{"20/11/2024", ""}},
		{"datetime", "20/11/2024 09:30:00", [2]string{"20/11/2024 09:30:00", ""}},
		{"checkbox", true, [2]string{"Yes", ""}}, {"checkbox", false, [2]string{"No", ""}},
		{"ontology-select", "CHMO:0000593 | 1H nuclear magnetic resonance spectroscopy",
			[2]string{"1H nuclear magnetic resonance spectroscopy", ""}},
		{"ontology-select", "CHMO:0000593", [2]string{"CHMO:0000593", ""}},
		{"future", "x", [2]string{"x", ""}}, {"future", obj("a", 1.0), [2]string{`{"a": 1}`, ""}}, {"future", 3.0, [2]string{"3", ""}},
	} {
		if got := oneRow(t, c.kind, c.value); got != c.want {
			t.Errorf("%s %v: %v, want %v", c.kind, c.value, got, c.want)
		}
	}
}

func TestEmptyValuesAreLeftOut(t *testing.T) {
	for _, c := range []struct {
		kind  string
		value any
	}{
		{"text", nil}, {"text", ""}, {"text", "   "}, {"checkbox", nil}, {"integer", nil}, {"select", ""}, {"table", nil},
		{"upload", obj("files", arr())}, {"upload", nil}, {"system-defined", ""}, {"input-group", nil}, {"drag_sample", nil},
		{"drag_sample", obj()}, {"datetime-range", nil}, {"wf-next", "abc"}, {"dummy", "x"}, {"formula-field", ""},
		{"text-formula", ""}, {"select-multi", nil}, {"future", nil},
	} {
		model := genericOf(element(nil, layer("l", field(c.kind, "f", c.value))))
		if len(sectionsOfModel(model)) != 0 {
			t.Errorf("%s %v: %v", c.kind, c.value, mustJSON(model["sections"]))
		}
	}
}

func TestSystemDefinedUnits(t *testing.T) {
	eq(t, oneRow(t, "system-defined", "25", "value_system", "C", "option_layers", "temperature"), [2]string{"25", "°C"})
	eq(t, oneRow(t, "system-defined", 3.5, "option_layers", "energy"), [2]string{"3.5", "eV"}) // no unit: the system's first
	eq(t, oneRow(t, "system-defined", "2", "value_system", "k_j", "option_layers", "energy"), [2]string{"2", "kJ"})
	eq(t, oneRow(t, "system-defined", "2", "value_system", "mystery"), [2]string{"2", "mystery"}) // an unknown key as it is
	eq(t, oneRow(t, "system-defined", "2", "value_system", "mm_s2"), [2]string{"2", "mm/s²"})     // found without its system
	eq(t, oneRow(t, "system-defined", "2"), [2]string{"2", ""})
	eq(t, UnitLabel("temperature", "K"), "K")
	eq(t, UnitLabel("nope", ""), "")
	eq(t, UnitLabel(nil, "rpm"), "rpm")
	eq(t, UnitLabel("molarity", "umol_l"), "µmol/L")
}

func TestSelectAndSelectMultiUseTheOptionLabels(t *testing.T) {
	options := parse(t, `{"cols": {"options": [{"key": "r", "label": "Red"}, {"key": "g", "label": "Green"}]}}`)
	subs := parse(t, `{"a": [{"id": "1", "type": "select", "value": "r"}, {"id": "2", "type": "select", "value": "g"},
		{"id": "3", "type": "select", "value": "x"}]}`)["a"]
	model := genericOf(element(options, layer("l", field("select", "s", "g", "option_layers", "cols"),
		field("select-multi", "m", nil, "position", 2.0, "option_layers", "cols", "sub_fields", subs),
		field("select", "u", "zz", "position", 3.0, "option_layers", "gone"))))
	deepEq(t, rows(t, model, "L"), map[string][2]string{"S": {"Green", ""}, "M": {"Red, Green, x", ""}, "U": {"zz", ""}})
}

func TestSelectOptionsComeFromTheElementTheClassOrTheRelease(t *testing.T) {
	options := func(label string) map[string]any {
		return parse(t, fmt.Sprintf(`{"select_options": {"o": {"options": [{"key": "a", "label": %q}]}}}`, label))
	}
	base := element(nil, layer("l", field("select", "s", "a", "option_layers", "o")))
	eq(t, rows(t, genericOf(base), "L")["S"], [2]string{"a", ""})
	klass := parse(t, `{"label": "K"}`)
	klass["properties_release"] = options("From class")
	eq(t, rows(t, GenericView(base, nil, "", klass), "L")["S"], [2]string{"From class", ""})
	base["element_klass"] = klass
	eq(t, rows(t, genericOf(base), "L")["S"], [2]string{"From class", ""})
	base["properties_release"] = options("From release")
	eq(t, rows(t, genericOf(base), "L")["S"], [2]string{"From class", ""}) // the class comes first
	dict(base["properties"])["select_options"] = options("Own")["select_options"]
	eq(t, rows(t, genericOf(base), "L")["S"], [2]string{"Own", ""})
}

func TestInputGroupAndDatetimeRange(t *testing.T) {
	subs := func(text string) any { return parse(t, `{"a": `+text+`}`)["a"] }
	group := field("input-group", "g", nil, "sub_fields", subs(`[{"id": "1", "type": "label", "value": "T ="},
		{"id": "2", "type": "number", "value": "20"},
		{"id": "3", "type": "system-defined", "value": "5", "value_system": "h", "option_layers": "duration"},
		{"id": "4", "type": "text", "value": ""}]`))
	eq(t, rows(t, genericOf(element(nil, layer("l", group))), "L")["G"][0], "T = 20 5 h")
	group["sub_fields"] = subs(`[{"id": "1", "type": "label", "value": "T ="}, {"id": "2", "type": "number", "value": ""}]`)
	eq(t, len(sectionsOfModel(genericOf(element(nil, layer("l", group))))), 0) // only a label is no value

	rangeOf := func(start, stop, duration, unit string) string {
		return oneRow(t, "datetime-range", nil, "sub_fields", subs(fmt.Sprintf(`[
			{"type": "text", "value": %q, "col_name": "timeStart"}, {"type": "text", "value": %q, "col_name": "timeStop"},
			{"type": "text", "value": %q, "col_name": "duration", "value_system": %q}]`, start, stop, duration, unit)))[0]
	}
	eq(t, rangeOf("a", "b", "3", "min"), "a - b (3 min(s))")
	eq(t, rangeOf("a", "", "", "d"), "a -")
	eq(t, rangeOf("", "", "4", "d"), "4 day(s)")
	eq(t, rangeOf("", "", "", "d"), "")
}

func TestUploadListsTheFileNames(t *testing.T) {
	value := parse(t, `{"files": [{"filename": "a.pdf", "label": "A"}, {"filename": "b.txt", "label": "b.txt"}, {"label": "x"}]}`)
	eq(t, oneRow(t, "upload", value)[0], "a.pdf (A), b.txt")
}

func TestALinkedElementWithoutATargetIsARow(t *testing.T) {
	row := func(more ...any) map[string]any {
		return with(parse(t, `{"el_id": 3, "el_type": "sample", "el_label": "S"}`), more...)
	}
	for _, kind := range []string{"drag_sample", "drag_element", "sys-reaction"} {
		model := genericOf(element(nil, layer("l", field(kind, "f", row("el_id", nil)))))
		deepEq(t, rows(t, model, "L"), map[string][2]string{"F": {"S", ""}})
	}
	model := genericOf(element(nil, layer("l", field("drag_element", "f", row("el_type", "element")))))
	jsonEq(t, sectionsOfModel(model)[0]["rows"], `[{"label": "F", "value": "S", "unit": ""}]`) // an element without its class
	reaction := genericOf(element(nil, layer("l", field("sys-reaction", "f", parse(t, `{"el_id": 8, "el_type": "reaction", "el_label": "R-1"}`)))))
	jsonEq(t, section(t, reaction, "L · F")["targets"], `[{"type": "reaction", "id": 8}]`)
	molecule := genericOf(element(nil, layer("l", field("drag_molecule", "f", parse(t, `{"el_id": 8, "el_type": "molecule", "el_label": "water"}`)))))
	eq(t, sectionsOfModel(molecule)[0]["rows"].([]map[string]any)[0]["value"], any("water"))
}

func TestATableWithUnitsSelectsAndALinkedSampleColumn(t *testing.T) {
	options := parse(t, `{"o": {"options": [{"key": "x", "label": "Ex"}]}}`)
	table := field("table", "t", nil,
		"sub_fields", parse(t, `{"a": [{"id": "c1", "type": "text", "col_name": "Name"},
			{"id": "c2", "type": "system-defined", "col_name": "Temp", "option_layers": "temperature", "value_system": "C"},
			{"id": "c3", "type": "select", "col_name": "Kind", "option_layers": "o"},
			{"id": "c4", "type": "drag_sample", "col_name": "Sample"}]}`)["a"],
		"sub_values", parse(t, `{"a": [{"id": "r", "c1": "one", "c2": {"value": "20", "value_system": "K"}, "c3": "x",
			"c4": {"value": {"el_id": 7, "el_type": "sample", "el_label": "API-7"}}},
			{"id": "s", "c1": "two", "c2": {"value": "", "value_system": "C"}}]}`)["a"])
	model := genericOf(element(options, layer("l", table)))
	jsonEq(t, section(t, model, "L · T"), `{"title": "L · T", "kind": "table", "columns": ["Name", "Temp", "Kind", "Sample"],
		"rows": [["one", "20 K", "Ex", "API-7"], ["two", "", "", ""]], "targets": [{"type": "sample", "id": 7}, null]}`)
}

// -- conditions ---------------------------------------------------------------------------------

func cond(layerKey, name string, value any, label ...string) any {
	c := obj("id", "x", "layer", layerKey, "field", name, "value", value, "label", "")
	if len(label) > 0 {
		c["label"] = label[0]
	}
	return c
}

func show(item map[string]any, layers map[string]any) bool {
	shown, _ := ShowProperties(item, layers)
	return shown
}

func TestShowPropertiesOperators(t *testing.T) {
	layers := obj("l", obj("fields", arr(field("select", "s", "a"), field("checkbox", "c", true), field("text", "t", "hello"))))
	a, b, c := cond("l", "s", "a"), cond("l", "s", "b"), cond("l", "t", "hello")
	shown, label := ShowProperties(obj(), layers)
	if !shown || label != "" {
		t.Fatal("no conditions: shown")
	}
	item := func(op any, conds ...any) map[string]any {
		m := obj("cond_fields", arr(conds...))
		if op != nil {
			m["cond_operator"] = op
		}
		return m
	}
	for _, tc := range []struct {
		name string
		item map[string]any
		want bool
	}{
		{"a", item(nil, a), true}, {"b", item(nil, b), false},
		{"any group", item(nil, b, c), true}, {"all groups: one fails", item(9.0, b, c), false},
		{"all groups", item(9.0, a, c), true}, {"none: b misses", item(0.0, b), true}, {"none: a matches", item(0.0, a), false},
		{"unknown operator", item(5.0, a), false},
		{"same field is one group", item(9.0, b, a), true},
		{"a field that is not there", item(nil, cond("nope", "s", "a")), false},
	} {
		if got := show(tc.item, layers); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	shown, label = ShowProperties(obj("cond_fields", arr(parse(t, `{"layer": "l", "value": "a"}`))), layers) // no field named
	if !shown || label != "" {
		t.Fatal("no field named: shown")
	}
}

func TestCheckboxConditionsAcceptTheWordsOfTheTemplateEditor(t *testing.T) {
	met := func(stored, wanted any) bool {
		layers := obj("l", obj("fields", arr(field("checkbox", "c", stored))))
		return show(obj("cond_fields", arr(cond("l", "c", wanted))), layers)
	}
	for _, c := range [][2]any{{true, "true"}, {true, "Yes"}, {true, "1"}, {true, true}, {false, "false"}, {nil, "no"}, {false, false}} {
		if !met(c[0], c[1]) {
			t.Errorf("%v %v should match", c[0], c[1])
		}
	}
	for _, c := range [][2]any{{true, "false"}, {false, "true"}, {nil, "true"}, {"x", "true"}} {
		if met(c[0], c[1]) {
			t.Errorf("%v %v should not match", c[0], c[1])
		}
	}
}

func TestSelectMultiConditions(t *testing.T) {
	chosen := field("select-multi", "m", nil, "sub_fields", arr(parse(t, `{"value": "a"}`), parse(t, `{"value": "b"}`)))
	layers := obj("l", obj("fields", arr(chosen)))
	if !show(obj("cond_fields", arr(cond("l", "m", "b"))), layers) || show(obj("cond_fields", arr(cond("l", "m", "z"))), layers) ||
		show(obj("cond_fields", arr(cond("l", "m", ""))), layers) {
		t.Fatal("chosen values")
	}
	layers = obj("l", obj("fields", arr(field("select-multi", "m", nil))))
	if !show(obj("cond_fields", arr(cond("l", "m", ""))), layers) { // nothing chosen = the empty value
		t.Fatal("empty")
	}
}

func TestConditionalFieldsAndLayersInAView(t *testing.T) {
	layers := []map[string]any{
		layer("a", field("select", "kind", "b", "position", 1.0, "option_layers", "o"),
			field("text", "only_a", "A!", "position", 2.0, "cond_fields", arr(cond("a", "kind", "a"))),
			field("text", "only_b", "B!", "position", 3.0, "label", "Beta only", "cond_fields", arr(cond("a", "kind", "b", "Shown for b"))),
			field("text", "both", "shown", "position", 4.0, "cond_operator", 9.0,
				"cond_fields", arr(cond("a", "kind", "b"), cond("c", "flag", true)))),
		layerWith(layer("b", field("text", "x", "hidden layer")), "cond_fields", arr(cond("a", "kind", "a"))),
		layerWith(layer("c", field("checkbox", "flag", true)), "cond_fields", arr(cond("a", "kind", "b"))),
	}
	layers[1]["label"], layers[2]["label"] = "Hidden", "Shown"
	model := genericOf(element(parse(t, `{"o": {"options": [{"key": "b", "label": "Bee"}]}}`), layers...))
	equalStrings(t, titles(model), []string{"A", "Shown"})
	deepEq(t, rows(t, model, "A"), map[string][2]string{"KIND": {"Bee", ""}, "Shown for b": {"B!", ""}, "BOTH": {"shown", ""}})
	deepEq(t, rows(t, model, "Shown"), map[string][2]string{"FLAG": {"Yes", ""}})
}

func TestAFieldDependingOnAHiddenFieldIsHiddenAndCyclesDoNotLoop(t *testing.T) {
	l := layer("a", field("select", "k", "x", "position", 1.0),
		field("text", "gate", "open", "position", 2.0, "cond_fields", arr(cond("a", "k", "other"))),
		field("text", "child", "kid", "position", 3.0, "cond_fields", arr(cond("a", "gate", "open"))),
		field("text", "p", "p", "position", 4.0, "cond_fields", arr(cond("a", "q", "q"))),
		field("text", "q", "q", "position", 5.0, "cond_fields", arr(cond("a", "p", "p"))))
	model := genericOf(element(nil, l))
	deepEq(t, rows(t, model, "A"), map[string][2]string{"K": {"x", ""}}) // gate is hidden, so is its child; p and q wait for each other
}

// -- formulas ---------------------------------------------------------------------------------------

func runFormula(text string, values map[string]float64, more ...any) string {
	var fields []any
	for _, name := range []string{"a", "b", "i"} {
		if v, ok := values[name]; ok {
			fields = append(fields, field("integer", name, v))
		}
	}
	return FormulaValue(field("formula-field", "g", nil, append([]any{"formula", text}, more...)...), obj("fields", arr(fields...)))
}

func TestFormulaField(t *testing.T) {
	for _, c := range []struct {
		text   string
		values map[string]float64
		want   string
	}{
		{"i*3", map[string]float64{"i": 7}, "21"}, {"a+b*2", map[string]float64{"a": 1, "b": 2}, "5"},
		{"(a+b)*2", map[string]float64{"a": 1, "b": 2}, "6"}, {"a/3", map[string]float64{"a": 1}, "0.33333"},
		{"2**3", nil, "8"}, {"2^3^2", nil, "512"}, {"-a+4", map[string]float64{"a": 1}, "3"},
		{"sqrt(a)", map[string]float64{"a": 16}, "4"}, {"missing+1", nil, "1"}, {"10%4", nil, "2"},
		{"a*1.5e1", map[string]float64{"a": 2}, "30"}, {"max(1,a)", map[string]float64{"a": 5}, "5"}, {"pi", nil, "3.14159"},
	} {
		if got := runFormula(c.text, c.values); got != c.want {
			t.Errorf("%s: %q, want %q", c.text, got, c.want)
		}
	}
}

func TestFormulaFieldDecimalsAndFailures(t *testing.T) {
	eq(t, runFormula("1/3", nil, "decimal", "2"), "0.33")
	eq(t, runFormula("1/3", nil, "decimal", 3.0), "0.333")
	eq(t, runFormula("1/3", nil, "decimal", "0"), "0.33333") // `toNullOrInt(decimal) || 5`
	for _, broken := range []string{"", "1/0", "(1", "1+", "foo(1)", "1 2", "$", "sqrt(-1)"} {
		eq(t, runFormula(broken, nil), "")
	}
	system := field("system-defined", "e", "2.5", "value_system", "eV")
	eq(t, FormulaValue(field("formula-field", "g", nil, "formula", "e*2"), obj("fields", arr(system))), "5")
}

func TestAnAdjustedFormulaValueIsShownToo(t *testing.T) {
	model := genericOf(element(nil, layer("l", field("integer", "i", 2.0), field("formula-field", "g", "9", "position", 2.0,
		"formula", "i*3", "canAdjust", "true"))))
	deepEq(t, rows(t, model, "L"), map[string][2]string{"I": {"2", ""}, "G": {"6", ""}, "G (adjusted)": {"9", ""}})
}

func TestTextFormula(t *testing.T) {
	layers := obj("l", obj("fields", arr(field("text", "a", "x"), field("text", "b", ""), field("integer", "n", 5.0),
		field("table", "t", nil, "sub_values", parse(t, `{"a": [{"c": "1"}, {"c": ""}, {"c": "3"}]}`)["a"]))))
	joined := func(subs ...string) string {
		var parsed []any
		for _, s := range subs {
			parsed = append(parsed, parse(t, s))
		}
		return TextFormulaValue(obj("text_sub_fields", arr(parsed...)), layers)
	}
	eq(t, joined(`{"layer": "l", "field": "a", "separator": "-"}`, `{"layer": "l", "field": "b", "separator": "-"}`,
		`{"layer": "l", "field": "n", "separator": ""}`), "x-5")
	eq(t, joined(`{"layer": "l", "field": "t[@@]c", "separator": "/"}`), "1/3/") // the last one too
	eq(t, joined(`{"layer": "l", "field": "a[@@]b[@@]c", "separator": "/"}`), "")
	eq(t, joined(`{"layer": "nope", "field": "a", "separator": "/"}`, `{"layer": "l", "field": "", "separator": "/"}`), "")
	eq(t, joined(`{"layer": "l", "field": "a"}`), "x")
}

// -- robustness ----------------------------------------------------------------------------------------

func TestLayerAndFieldOrder(t *testing.T) {
	layers := []map[string]any{
		layerWith(layer("late", field("text", "x", "x1")), "position", 30.0),
		layerWith(layer("first", field("text", "b", "b2", "position", 2.0), field("text", "a", "a1", "position", 1.0)), "position", 10.0),
		layerWith(layer("wf2", field("text", "w", "w")), "position", 20.0, "wf_position", 2.0),
		layerWith(layer("wf1", field("text", "w", "w")), "position", 20.0, "wf_position", 1.0),
	}
	for i, label := range []string{"Late", "First", "Wf two", "Wf one"} {
		layers[i]["label"] = label
	}
	data := element(nil, layers...)
	for entry, position := range map[string]float64{"late": 30, "first": 10, "wf2": 20, "wf1": 20} {
		dict(dict(dict(data["properties"])["layers"])[entry])["position"] = position
	}
	model := genericOf(data)
	equalStrings(t, titles(model), []string{"First", "Wf one", "Wf two", "Late"})
	equalStrings(t, labels(t, model, "First"), []string{"A", "B"})
}

func TestALayerWithoutLabelUsesItsKeyAndANameTheElementLacks(t *testing.T) {
	l := layer("lay", field("text", "f", "v"))
	l["label"] = ""
	equalStrings(t, titles(genericOf(element(nil, l))), []string{"lay"})
	data := element(nil, layer("l", field("text", "f", "v")))
	data["name"] = ""
	eq(t, genericOf(data)["title"], any("G-1"))
	eq(t, genericOf(data)["subtitle"], any(""))
}

func TestGarbageNeverFails(t *testing.T) {
	junk := []string{`null`, `3`, `"x"`, `[]`, `{}`, `{"layers": null}`,
		`{"layers": {"a": null, "b": {"fields": null}, "c": {"fields": [null, 3]}}}`,
		`{"layers": {"a": {"key": "a", "fields": [{"type": null, "field": null, "value": {"x": [1]},
			"cond_fields": [null, 3, {"layer": 1}], "sub_fields": "no"}]}}}`}
	for _, text := range junk {
		properties := parse(t, `{"p": `+text+`}`)["p"]
		for _, extra := range []map[string]any{{}, {"segments": arr(nil, 3.0, parse(t, `{"properties": `+text+`}`)),
			"element_klass": arr(1.0), "user_labels": 3.0}} {
			model := genericOf(with(parse(t, `{"id": 1, "name": null}`), "properties", properties, "segments", extra["segments"],
				"element_klass", extra["element_klass"], "user_labels", extra["user_labels"]))
			jsonOf(t, model)
			if _, ok := model["sections"].([]Section); !ok {
				t.Fatal("sections")
			}
			SegmentSections(map[string]any{"segments": extra["segments"]})
		}
	}
	subs := func(text string) any { return parse(t, `{"a": `+text+`}`)["a"] }
	fields := []any{
		field("table", "t", nil, "sub_fields", subs(`[null, {"id": "a"}, {"type": "select"}]`), "sub_values", subs(`[null, 3, {"a": {"x": 1}}]`)),
		field("input-group", "g", nil, "sub_fields", subs(`[3, null, {"type": "system-defined", "value": "1"}]`)),
		field("formula-field", "f", nil, "formula", "1+"), field("text-formula", "x", nil, "text_sub_fields", subs(`[3, {}]`)),
		field("upload", "u", "text"), field("select-multi", "m", nil, "sub_fields", subs(`[null, 3]`)),
		field("datetime-range", "r", nil, "sub_fields", subs(`[null, 3]`)), field("drag_sample", "d", "text"),
	}
	jsonOf(t, genericOf(element(nil, layer("l", fields...))))
}

func TestAHugeUnknownValueIsClipped(t *testing.T) {
	value := oneRow(t, "future", obj("k", strings.Repeat("x", 5000)))[0]
	if len([]rune(value)) > MaxRaw+3 || !strings.HasSuffix(value, "...") {
		t.Fatal(len(value))
	}
}

// -- segments --------------------------------------------------------------------------------------------

func TestSegmentsOnAnyElement(t *testing.T) {
	seg := func(label, text string, more ...any) map[string]any {
		properties := obj("layers", obj("one", obj("key", "one", "label", "One", "position", 1.0, "fields", arr(field("text", "t", text)))))
		for i := 0; i+1 < len(more); i += 2 {
			properties[more[i].(string)] = more[i+1]
		}
		return obj("id", 1, "klass_label", label, "properties", properties)
	}
	data := obj("segments", arr(seg("Alpha", "first"), seg("Beta", ""), seg("", "no label"),
		seg("Gamma", "", "select_options", obj()), obj("id", 5)))
	sections := SegmentSections(data)
	var got []string
	for _, s := range sections {
		got = append(got, s["title"].(string))
	}
	equalStrings(t, got, []string{"Alpha · One", "Segment · One"})
	eq(t, len(SegmentSections(obj())), 0)
	eq(t, len(SegmentSections(obj("segments", nil))), 0)
	chosen := seg("Sel", "", "select_options", parse(t, `{"o": {"options": [{"key": "k", "label": "Kay"}]}}`))
	dict(dict(dict(chosen["properties"])["layers"])["one"])["fields"] = arr(field("select", "s", "k", "option_layers", "o"))
	jsonEq(t, SegmentSections(obj("segments", arr(chosen)))[0]["rows"], `[{"label": "S", "value": "Kay", "unit": ""}]`)
	delete(dict(chosen["properties"]), "select_options")
	chosen["properties_release"] = parse(t, `{"select_options": {"o": {"options": [{"key": "k", "label": "Release"}]}}}`)
	eq(t, SegmentSections(obj("segments", arr(chosen)))[0]["rows"].([]map[string]any)[0]["value"], any("Release"))
}
