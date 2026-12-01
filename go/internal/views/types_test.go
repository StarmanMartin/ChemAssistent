package views

import (
	"fmt"
	"strings"
	"testing"
)

// Port of tests/test_element_types.py.

func build(t testing.TB, typ, file string, images map[string]Image) Model {
	t.Helper()
	model, ok := RawAdapter(typ, load(t, file), images, "http://eln/x")
	if !ok {
		t.Fatalf("no adapter %s", typ)
	}
	return model
}

var allTypes = []struct{ typ, file string }{
	{"research_plan", "research_plan_v401.json"}, {"research_plan", "research_plan_fields_v401.json"},
	{"research_plan", "research_plan_v312.json"},
	{"wellplate", "wellplate_v401.json"}, {"wellplate", "wellplate_readouts_v401.json"}, {"wellplate", "wellplate_v312.json"},
	{"screen", "screen_v401.json"}, {"screen", "screen_v312.json"},
	{"cell_line", "cell_line_v401.json"}, {"cell_line", "cell_line_full_v401.json"},
	{"device_description", "device_description_v401.json"}, {"device_description", "device_description_full_v401.json"},
	{"sequence_based_macromolecule_sample", "sbmm_v401.json"}, {"sequence_based_macromolecule_sample", "sbmm_modified_v401.json"},
}

func TestRegistry(t *testing.T) {
	// element_types' six types plus sample and reaction of element_views
	for _, typ := range []string{"research_plan", "wellplate", "screen", "cell_line", "device_description",
		"sequence_based_macromolecule_sample"} {
		if !Supported(typ) {
			t.Errorf("%s has no adapter", typ)
		}
	}
	for typ := range imageRefs {
		if !Supported(typ) {
			t.Errorf("image refs of %s without adapter", typ)
		}
	}
}

func TestModelShapeAndNoEmptyValues(t *testing.T) {
	for _, c := range allTypes {
		t.Run(c.typ+"/"+c.file, func(t *testing.T) {
			model := build(t, c.typ, c.file, nil)
			if model["type"] != c.typ || model["title"] == "" || model["url"] != "http://eln/x" || model["unsupported"] != nil {
				t.Fatalf("%v", model["title"])
			}
			if len(sectionsOfModel(model)) == 0 {
				t.Fatal("no sections")
			}
			for _, sec := range sectionsOfModel(model) {
				switch sec["kind"] {
				case "fields":
					rows := sec["rows"].([]map[string]any)
					if len(rows) == 0 {
						t.Fatal("empty fields section")
					}
					for _, r := range rows {
						if r["value"] == "" {
							t.Fatal("empty value")
						}
					}
				case "table":
					rows := sec["rows"].([][]string)
					if len(rows) == 0 {
						t.Fatal("empty table")
					}
					for _, r := range rows {
						if len(r) != len(tableColumns(sec)) {
							t.Fatal("row width")
						}
					}
					if targets, has := sec["targets"]; has && len(targets.([]Target)) != len(rows) {
						t.Fatal("targets")
					}
				case "text", "image":
				default:
					t.Fatalf("kind %v", sec["kind"])
				}
			}
			jsonOf(t, model) // plain data
		})
	}
}

func TestAdaptersSurviveGarbage(t *testing.T) {
	for _, typ := range SupportedTypes() {
		for _, data := range []string{`{}`, `{"id": 1}`, `{"id": 1, "body": "x", "wells": null, "wellplates": 3,
			"research_plans": [null], "cellline_material": [], "sequence_based_macromolecule": "x",
			"operators": ["a"], "readout_titles": 4}`} {
			model, _ := RawAdapter(typ, parse(t, data), nil, "")
			eq(t, model["type"], any(typ))
		}
	}
}

// -- research plan ------------------------------------------------------------------------

func TestResearchPlanBodyInOrder(t *testing.T) {
	data := load(t, "research_plan_v401.json")
	refs := ImageRefs("research_plan", data)
	eq(t, len(refs), 1)
	var key, path string
	for key, path = range refs {
	}
	eq(t, path, "/api/v1/attachments/image/-1?identifier=7a90991f-6016-4f2e-bd10-7d6e94906504")
	image := Image{Mime: "image/png", Data: "AAAA", Encoding: "base64"}
	model, _ := RawAdapter("research_plan", data, map[string]Image{key: image}, "")
	equalStrings(t, kinds(model), []string{"text", "image", "text", "table"})
	secs := sectionsOfModel(model)
	eq(t, secs[0]["text"], any("Main Header"))
	eq(t, secs[2]["text"], any("Super Text"))
	deepEq(t, secs[1]["image"], image)
	if !strings.Contains(secs[1]["title"].(string), "kadi.png") {
		t.Fatal(secs[1]["title"])
	}
	table := secs[3]
	equalStrings(t, tableColumns(table), []string{"Name", "Age", "Is Developer"})
	equalRows(t, table["rows"].([][]string), []string{"Mr. X", "30", ""}, []string{"Mr. Y", "40", ""})
	eq(t, model["title"], any("New Research Plan"))
	eq(t, model["subtitle"], any("API-RP7"))
	eq(t, len(notes(model)), 0)
}

func TestResearchPlanWithoutLoadedImageSaysSo(t *testing.T) {
	model := build(t, "research_plan", "research_plan_v401.json", nil)
	equalStrings(t, kinds(model), []string{"text", "text", "table"})
	if !strings.Contains(notes(model)[0], "could not be loaded") {
		t.Fatal(notes(model))
	}
}

func TestResearchPlanFieldsTargetsAndImagePaths(t *testing.T) {
	data := load(t, "research_plan_fields_v401.json")
	deepEq(t, ImageRefs("research_plan", data), map[string]string{
		"body:c1f5": "/images/research_plans/0f3a9c1d.svg", // ketcher field
		"body:c1f6": "/images/research_plans/1234.png"})    // legacy image (public name with a dot)
	model, _ := RawAdapter("research_plan", data, map[string]Image{"body:c1f5": SVG("<svg/>")}, "")
	jsonEq(t, section(t, model, "Sample")["targets"], `[{"type": "sample", "id": 325}]`)
	jsonEq(t, section(t, model, "Reaction")["targets"], `[{"type": "reaction", "id": 41}]`)
	eq(t, section(t, model, "Structure")["kind"], any("image"))
	jsonEq(t, section(t, model, "Wellplates")["targets"], `[{"type": "wellplate", "id": 14}]`)
	if !contains(notes(model), "future_field") || !contains(notes(model), "Image: old.png") {
		t.Fatal(notes(model))
	}
}

func TestResearchPlanRichtextMarkupWhenTheHelperGivesIt(t *testing.T) {
	data := parse(t, `{"id": 1, "name": "x", "body": [{"id": "a", "type": "richtext", "value": {"ops": [{"insert": "A & B <c>\n"}]}}]}`)
	model, _ := RawAdapter("research_plan", data, nil, "")
	sec := sectionsOfModel(model)[0]
	eq(t, sec["text"], any("A & B <c>"))
	markup := sec["markup"].(string)
	if !strings.Contains(markup, "&amp;") || strings.Contains(markup, "<c>") {
		t.Fatal(markup)
	}
}

func TestResearchPlanV312(t *testing.T) {
	eq(t, sectionsOfModel(build(t, "research_plan", "research_plan_v312.json", nil))[0]["text"], any("Hello"))
}

// -- wellplate -------------------------------------------------------------------------------

func TestRowLabelsAndPositions(t *testing.T) {
	var got []string
	for _, i := range []int{0, 1, 26, 27, 28, 52, 53, 104} {
		got = append(got, RowLabel(i))
	}
	equalStrings(t, got, []string{"", "A", "Z", "AA", "AB", "AZ", "BA", "CZ"})
	eq(t, WellPosition(parse(t, `{"position": {"x": 2, "y": 2}}`)), "B2")
	eq(t, WellPosition(parse(t, `{"position": {"x": 12, "y": 8}}`)), "H12")
	eq(t, WellPosition(parse(t, `{}`)), "n/a")
	eq(t, WellPosition(parse(t, `{"position": {"x": 0, "y": 1}}`)), "n/a")
}

func wellsSection(t *testing.T, m Model) Section {
	t.Helper()
	for _, s := range sectionsOfModel(m) {
		if strings.HasPrefix(s["title"].(string), "Wells") {
			return s
		}
	}
	t.Fatal("no wells table")
	return nil
}

func TestWellplateListsOnlyFilledWells(t *testing.T) {
	model := build(t, "wellplate", "wellplate_v401.json", nil)
	eq(t, rows(t, model, "Wellplate")["Size"], [2]string{"96 (12x8)", ""})
	wells := wellsSection(t, model)
	eq(t, wells["title"], any("Wells (1 of 4 filled)"))
	equalStrings(t, tableColumns(wells)[:5], []string{"Position", "Name", "External label", "Sum formula", "Molarity (M)"})
	equalRows(t, wells["rows"].([][]string), []string{"B2", "API-259-2", "", "BH3", ""})
	jsonEq(t, wells["targets"], `[{"type": "sample", "id": 324}]`)
}

func TestWellplateReadoutsAndAdditive(t *testing.T) {
	model := build(t, "wellplate", "wellplate_readouts_v401.json", nil)
	eq(t, rows(t, model, "Wellplate")["Readouts"], [2]string{"Readout1, Readout2", ""})
	wells := section(t, model, "Wells (4 of 4 filled)")
	columns := tableColumns(wells)
	equalStrings(t, columns[len(columns)-3:], []string{"Additive", "Readout1", "Readout2"})
	row := wells["rows"].([][]string)[2]
	equalStrings(t, row[len(row)-3:], []string{"DMSO", "0.12 mg", "12 GW"})
	if _, has := wells["targets"]; has { // no well with a sample: no targets (the key is optional)
		t.Fatal("targets")
	}
}

func TestWellplateWithoutFilledWellsHasNoWellsTable(t *testing.T) {
	data := load(t, "wellplate_v401.json")
	var kept []any
	for _, w := range data["wells"].([]any) {
		if !truthy(dict(w)["sample"]) {
			kept = append(kept, w)
		}
	}
	data["wells"] = kept
	model, _ := RawAdapter("wellplate", data, nil, "")
	for _, title := range titles(model) {
		if strings.HasPrefix(title, "Wells") {
			t.Fatal(title)
		}
	}
}

func TestWellplateV312SizeAndDecoupledSample(t *testing.T) {
	model := build(t, "wellplate", "wellplate_v312.json", nil)
	eq(t, rows(t, model, "Wellplate")["Size"], [2]string{"96", ""})
	equalRows(t, section(t, model, "Wells (1 of 2 filled)")["rows"].([][]string),
		[]string{"A1", "S-9", "ext", "C2H6O", "0.5", "7.2 pH"})
}

func TestWellplateCapsTheRows(t *testing.T) {
	data := load(t, "wellplate_v401.json")
	well := data["wells"].([]any)[0]
	var wells []any
	for i := 0; i < MaxTableRows+30; i++ {
		wells = append(wells, with(dict(well), "position", parse(t, fmt.Sprintf(`{"x": %d, "y": %d}`, 1+i%50, 1+i/50))))
	}
	data["wells"] = wells
	model, _ := RawAdapter("wellplate", data, nil, "")
	table := wellsSection(t, model)
	eq(t, len(table["rows"].([][]string)), MaxTableRows)
	eq(t, len(table["targets"].([]Target)), MaxTableRows)
	if !strings.Contains(notes(model)[0], "first 200") {
		t.Fatal(notes(model))
	}
}

// -- screen ---------------------------------------------------------------------------------

func TestScreen(t *testing.T) {
	model := build(t, "screen", "screen_v401.json", nil)
	eq(t, model["title"], any("API test screen"))
	deepEq(t, rows(t, model, "Screen"), map[string][2]string{"Collaborator": {"Dr. Example", ""}, "Requirements": {"none", ""},
		"Conditions": {"37 °C", ""}, "Result": {"All wells grew", ""}})
	plates := section(t, model, "Wellplates")
	equalRows(t, plates["rows"].([][]string), []string{"Plate 1-Split", "Control plate"}, []string{"Readout plate", ""})
	jsonEq(t, plates["targets"], `[{"type": "wellplate", "id": 16}, {"type": "wellplate", "id": 17}]`)
	jsonEq(t, section(t, model, "Research plans")["targets"], `[{"type": "research_plan", "id": 8}]`)
	if hasSection(model, "Description") {
		t.Fatal("empty description")
	}
}

func TestScreenV312(t *testing.T) {
	deepEq(t, rows(t, build(t, "screen", "screen_v312.json", nil), "Screen"), map[string][2]string{"Conditions": {"rt", ""}})
}

// -- cell line --------------------------------------------------------------------------------

func TestCellLineRecordedAndFull(t *testing.T) {
	model := build(t, "cell_line", "cell_line_v401.json", nil)
	common := rows(t, model, "Common properties")
	eq(t, common["Organism"], [2]string{"Homo sapiens", ""})
	eq(t, common["Tissue"], [2]string{"cervix", ""})
	if _, has := common["Disease"]; has {
		t.Fatal("Disease")
	}
	specific := rows(t, model, "Sample specific properties")
	eq(t, specific["Amount"], [2]string{"1000", "cells"})
	eq(t, specific["Passage"], [2]string{"4", ""})
	full := build(t, "cell_line", "cell_line_full_v401.json", nil)
	eq(t, rows(t, full, "Common properties")["Biosafety level"], [2]string{"Biosafety level 2", ""})
	eq(t, rows(t, full, "Common properties")["Opt. growth temperature"], [2]string{"37", ""})
	eq(t, rows(t, full, "Sample specific properties")["Contamination"], [2]string{"none", ""})
	eq(t, full["subtitle"], any("API-kind-c89a2c · ATCC"))
}

// -- device description -----------------------------------------------------------------------

func TestDeviceDescription(t *testing.T) {
	model := build(t, "device_description", "device_description_v401.json", nil)
	if !strings.HasPrefix(model["title"].(string), "API test device") {
		t.Fatal(model["title"])
	}
	eq(t, model["subtitle"], any("API-Dev2"))
	eq(t, rows(t, model, "General description")["Manufacturer name"], [2]string{"Acme", ""})
	eq(t, rows(t, model, "General description")["Tags"], [2]string{"nmr", ""})
	for _, title := range []string{"Operators", "Maintenance", "Physical descriptions"} {
		if hasSection(model, title) {
			t.Fatal(title)
		}
	}
}

func indexOf(list []string, item string) int {
	for i, entry := range list {
		if entry == item {
			return i
		}
	}
	return -1
}

func TestDeviceDescriptionFull(t *testing.T) {
	model := build(t, "device_description", "device_description_full_v401.json", nil)
	eq(t, rows(t, model, "Physical descriptions")["Weight"], [2]string{"450", "kg"})
	equalRows(t, section(t, model, "Operators")["rows"].([][]string), []string{"A. Operator", "123", "a@example.org", "technical", ""})
	equalStrings(t, tableRows(t, model, "Planned maintenance")[0][:5], []string{"2026-12-01", "inspection", "Yearly", "planned", "120.5"})
	eq(t, rows(t, model, "Maintenance")["Scheduling"], [2]string{"yearly", ""})
	eq(t, rows(t, model, "Version specific information")["Identifier (DOI)"], [2]string{"10.1234/abc", ""})
	order := titles(model)
	if !(indexOf(order, "General description") < indexOf(order, "Version specific information") &&
		indexOf(order, "Version specific information") < indexOf(order, "Operators") &&
		indexOf(order, "Operators") < indexOf(order, "Maintenance")) {
		t.Fatal(order)
	}
	if !contains(notes(model), "ontologies") {
		t.Fatal(notes(model))
	}
}

// -- SBMM sample ------------------------------------------------------------------------------

func TestSBMMRecordedReferenceProtein(t *testing.T) {
	model := build(t, "sequence_based_macromolecule_sample", "sbmm_v401.json", nil)
	protein := rows(t, model, "Protein")
	eq(t, protein["UniProt number"], [2]string{"P69905", ""})
	if !strings.HasPrefix(protein["Derivation"][0], "Protein used as described") {
		t.Fatal(protein["Derivation"])
	}
	eq(t, protein["Sequence mass"], [2]string{"15.258", "kD"})
	eq(t, protein["Organism"], [2]string{"Homo sapiens", ""})
	if !strings.HasPrefix(section(t, model, "Sequence")["text"].(string), "MVLSPADKTN") || hasSection(model, "Modifications") {
		t.Fatal("sequence / modifications")
	}
	eq(t, rows(t, model, "Sample characteristics")["Short label"], [2]string{"API-sbmmS1", ""})
}

func TestSBMMModificationsAndAmounts(t *testing.T) {
	model := build(t, "sequence_based_macromolecule_sample", "sbmm_modified_v401.json", nil)
	deepEq(t, rows(t, model, "Modifications"), map[string][2]string{"N-terminal": {"Acetyl", ""},
		"Phosphorylation": {"Ser: Ser12", ""}, "Acetylation": {"Lysin No: 2", ""}})
	chars := rows(t, model, "Sample characteristics")
	eq(t, chars["Concentration"], [2]string{"2.5", "ng/L"})
	eq(t, chars["Activity in U/L"], [2]string{"100", "U/L"})
	eq(t, chars["Function or application"], [2]string{"Enzyme", ""})
	eq(t, chars["Obtained by"], [2]string{"Purchased", ""})
	if _, has := chars["Molarity"]; has { // no value: no bare unit either
		t.Fatal("Molarity")
	}
}
