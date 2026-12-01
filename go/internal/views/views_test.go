package views

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/detailslogic"
)

// Port of tests/test_element_views.py (the live tests through the real helper
// are round 2: eln.Source.Details).

func TestFmtNumber(t *testing.T) {
	for _, c := range []struct {
		value  any
		digits int
		want   string
	}{
		{nil, 4, ""}, {"", 4, ""}, {"  ", 4, ""}, {12, 4, "12"}, {"12", 4, "12"}, {1.5, 4, "1.5"}, {1.0, 4, "1"},
		{122.12133999999999, 4, "122.1213"}, {122.12133999999999, 6, "122.12134"}, {"0.98", 4, "0.98"},
		{0.00004, 4, "0"}, {-0.00001, 4, "0"}, {"n/a", 4, "n/a"}, {math.NaN(), 4, ""}, {math.Inf(1), 4, ""},
		{true, 4, ""}, {json.Number("12"), 4, "12"}, {json.Number("1.50"), 4, "1.5"}, {"+5", 4, "5"}, {"-0", 4, "0"},
		{"007", 4, "7"}, {"1e3", 4, "1000"}, {2.675, 2, "2.67"}, {0.5, 0, "0"}, {1.5, 0, "2"}, {2.5, 0, "2"},
		{"123456789012345678901234567890", 4, "123456789012345678901234567890"},
	} {
		if got := FmtNumber(c.value, c.digits); got != c.want {
			t.Errorf("FmtNumber(%#v, %d) = %q, want %q", c.value, c.digits, got, c.want)
		}
	}
}

func TestDeltaText(t *testing.T) {
	eq(t, DeltaText(nil), "")
	eq(t, DeltaText("  plain "), "plain")
	delta := parse(t, `{"ops": [{"insert": "Hello "}, {"insert": {"image": "x.png"}}, {"insert": "world\n"},
		{"insert": "Second", "attributes": {"bold": true}}, {"insert": "\n"}]}`)
	eq(t, DeltaText(delta), "Hello world\nSecond")
	text, _ := json.Marshal(plain(delta))
	eq(t, DeltaText(string(text)), "Hello world\nSecond")
	eq(t, DeltaText(`{"ops": broken`), `{"ops": broken`)
	eq(t, DeltaText(parse(t, `{"ops": []}`)), "")
	eq(t, DeltaText(5), "")
	eq(t, DeltaText("{\"ops\": [{\"insert\": \"raw\ttab\"}]}"), "raw\ttab") // json.loads(strict=False)
}

// -- the sample, ELN 4.0.1 (recorded) ------------------------------------------

func TestSampleV401HeaderAndOrder(t *testing.T) {
	data := load(t, "sample_v401.json")
	model := view(t, "sample", data, map[string]Image{"image": SVG("<svg/>")}, "http://eln/mydb/collection/1/sample/325")
	eq(t, model["type"], any("sample"))
	eq(t, model["title"], any("Benzoic acid test"))
	eq(t, model["subtitle"], any("TST-1 · C7H6O2"))
	eq(t, model["updated_at"], any(str(data["updated_at"])))
	if !strings.HasSuffix(model["url"].(string), "/sample/325") || str(model["id"]) != "325" {
		t.Fatalf("%v %v", model["id"], model["url"])
	}
	deepEq(t, model["image"], SVG("<svg/>"))
	equalStrings(t, titles(model), []string{"Sample", "Molecule", "Amount (target)", "Purity and density",
		"Physical properties", "Solvents", "Description", "Chemical identifiers", "Elemental composition"})
	jsonOf(t, model) // plain data
}

func TestSampleV401ValuesAndUnits(t *testing.T) {
	model := SampleView(load(t, "sample_v401.json"), nil, "")
	if model["image"] != nil || model["url"] != "" {
		t.Fatal("no image, no url")
	}
	sample := rows(t, model, "Sample")
	eq(t, sample["Molecule name"], [2]string{"benzoic acid", ""})
	eq(t, sample["Location"], [2]string{"Shelf 3", ""})
	eq(t, sample["External label"], [2]string{"EXT-1", ""})
	eq(t, sample["Stereo abs"], [2]string{"any", ""})
	for _, label := range []string{"Anhydrous", "Decoupled", "Inventory label"} {
		if _, has := sample[label]; has {
			t.Fatalf("%s should be left out", label)
		}
	}
	molecule := rows(t, model, "Molecule")
	eq(t, molecule["Molecular mass"], [2]string{"122.12134", "g/mol"})
	eq(t, molecule["Exact mass"], [2]string{"122.036779", "g/mol"})
	eq(t, molecule["CAS"], [2]string{"65-85-0", ""})
	eq(t, molecule["Sum formula"], [2]string{"C7H6O2", ""})
	// 1.5 g, density 1.27 g/ml, purity 0.98, M = 122.12134: the web client's mg / ml / mmol
	amount := rows(t, model, "Amount (target)")
	eq(t, amount["Mass"], [2]string{"1500", "mg"})
	eq(t, amount["Volume"], [2]string{"1.1811", "ml"})
	eq(t, amount["Amount of substance"], [2]string{"12.0372", "mmol"})
	purity := rows(t, model, "Purity and density")
	eq(t, len(purity), 2)
	eq(t, purity["Purity/Concentration"], [2]string{"0.98", ""})
	eq(t, purity["Density"], [2]string{"1.27", "g/ml"})
	physical := rows(t, model, "Physical properties")
	eq(t, physical["Melting point"], [2]string{"121 – 123", "°C"})
	eq(t, physical["Boiling point"], [2]string{"249", "°C"}) // lower = upper
	eq(t, physical["Flash point"], [2]string{"121", "°C"})
	eq(t, physical["Physical state"], [2]string{"Solid", ""})
	eq(t, physical["Moisture"], [2]string{"0.5", "%"})
	eq(t, physical["Particle size"], [2]string{"20", "µm"})
	eq(t, physical["Soluble in"], [2]string{"hot water", ""})
	jsonEq(t, section(t, model, "Solvents"), `{"title": "Solvents", "kind": "table", "columns": ["Label", "Ratio"], "rows": [["Water", "1"]]}`)
	jsonEq(t, section(t, model, "Description"), `{"title": "Description", "kind": "text",
		"text": "Recrystallised from water.\nSecond line.", "markup": "Recrystallised from water.\nSecond line."}`)
	ident := rows(t, model, "Chemical identifiers")
	eq(t, ident["InChIKey"][0], "WPYMKLBDIGXBTP-UHFFFAOYSA-N")
	eq(t, ident["Canonical SMILES"][0], "OC(=O)c1ccccc1")
	equalStrings(t, tableRows(t, model, "Elemental composition")[0], []string{"C", "68.85 %", ""})
}

func TestEmptyValuesAndSectionsAreLeftOut(t *testing.T) {
	model := SampleView(parse(t, `{"id": 1, "type": "sample", "name": "", "molecule": {}, "xref": {}, "solvent": [], "description": ""}`), nil, "")
	eq(t, len(sectionsOfModel(model)), 0)
	eq(t, model["title"], any(""))
	eq(t, model["subtitle"], any(""))
	eq(t, len(notes(model)), 0)
	model = SampleView(parse(t, `{"id": 2, "name": "x", "short_label": "A-1", "stereo": {}, "location": "  ",
		"melting_point": "", "target_amount_value": 0, "density": 0, "molarity_value": 0.0, "purity": null}`), nil, "")
	equalStrings(t, titles(model), []string{"Sample"})
	equalStrings(t, labels(t, model, "Sample"), []string{"Sample name", "Short label"})
}

func TestTitleFallsBackToTheMolecule(t *testing.T) {
	data := load(t, "sample_v401.json")
	data["name"] = ""
	eq(t, SampleView(data, nil, "")["title"], any("benzoic acid")) // showed_name
	data["showed_name"] = ""
	eq(t, SampleView(data, nil, "")["title"], any("benzoic acid")) // iupac_name
}

func TestVolumeFromMolarityAndAmountsInOtherUnits(t *testing.T) {
	data := with(load(t, "sample_v401.json"), "density", 0.0, "molarity_value", 0.5, "target_amount_value", 0.2,
		"target_amount_unit", "l", "real_amount_value", 0.0, "purity", 1.0, "metrics", "mmmm")
	amount := rows(t, SampleView(data, nil, ""), "Amount (target)")
	eq(t, amount["Volume"], [2]string{"200", "ml"})
	eq(t, amount["Amount of substance"], [2]string{"100", "mmol"}) // 0.2 l * 0.5 M
	eq(t, amount["Mass"], [2]string{"12212.134", "mg"})
	data = with(data, "density", 1.27, "molarity_value", 0.0, "target_amount_value", 10.0, "target_amount_unit", "mol", "purity", 1.0)
	amount = rows(t, SampleView(data, nil, ""), "Amount (target)")
	if !strings.HasPrefix(amount["Mass"][0], "1221213") {
		t.Fatal(amount["Mass"])
	}
	eq(t, amount["Amount of substance"], [2]string{"10000", "mmol"})
}

func TestMetricsChooseThePrefixAndNoDensityMeansNoVolume(t *testing.T) {
	data := with(load(t, "sample_v401.json"), "metrics", "unun", "density", 0.0, "molarity_value", 0.0)
	amount := rows(t, SampleView(data, nil, ""), "Amount (target)")
	eq(t, amount["Mass"], [2]string{"1500000", "µg"})
	if _, has := amount["Volume"]; has {
		t.Fatal("no volume")
	}
	eq(t, amount["Amount of substance"][1], "µmol") // metrics[2] is the substance amount's prefix
	data["metrics"] = "nnnn"
	eq(t, rows(t, SampleView(data, nil, ""), "Amount (target)")["Mass"], [2]string{"1.5", "g"})
}

func TestRealAmountHasItsOwnSectionAndDecoupledUsesOwnMass(t *testing.T) {
	data := with(load(t, "sample_v401.json"), "real_amount_value", 0.75, "real_amount_unit", "g")
	model := SampleView(data, nil, "")
	eq(t, rows(t, model, "Amount (real)")["Mass"], [2]string{"750", "mg"})
	if !hasSection(model, "Amount (target)") {
		t.Fatal("target stays")
	}
	data = with(data, "decoupled", true, "molecular_mass", 100.0, "sum_formula", "X2")
	model = SampleView(data, nil, "")
	molecule := rows(t, model, "Molecule")
	eq(t, molecule["Molecular mass"], [2]string{"100", "g/mol"})
	if _, has := molecule["Exact mass"]; has {
		t.Fatal("no exact mass")
	}
	eq(t, rows(t, model, "Sample")["Decoupled"], [2]string{"yes", ""})
	eq(t, model["subtitle"], any("TST-1 · X2"))
}

func TestRanges(t *testing.T) {
	for _, c := range []struct{ data, want string }{
		{`{"melting_point": "-Infinity..65.0"}`, "<65"},
		{`{"melting_point": "300.0..Infinity"}`, "300"},
		{`{"melting_point": "65.0...68.5"}`, "65 – 68.5"},
		{`{"melting_point_lowerbound": 10, "melting_point_upperbound": 12}`, "10 – 12"},
		{`{"melting_point": "Infinity..Infinity"}`, ""},
		{`{"melting_point": null}`, ""},
		{`{"xref": {"melting_point_label": ">300"}, "melting_point": "300..300"}`, ">300"},
	} {
		if got := rangeText(parse(t, c.data), "melting_point"); got != c.want {
			t.Errorf("%s: %q, want %q", c.data, got, c.want)
		}
	}
	model := SampleView(parse(t, `{"id": 1, "xref": {"melting_point_decomposed": true}}`), nil, "")
	eq(t, rows(t, model, "Physical properties")["Melting point"][0], "Decomposed")
}

func TestImageLimitNote(t *testing.T) {
	data := load(t, "sample_v401.json")
	big := SVG("<svg>" + strings.Repeat("x", MaxImageBytes) + "</svg>")
	model := SampleView(data, &big, "")
	if model["image"] != nil {
		t.Fatal("too big")
	}
	equalStrings(t, notes(model), []string{ImageTooLarge})
	small := SVG("<svg>" + strings.Repeat("x", 1000) + "</svg>")
	if SampleView(data, &small, "")["image"] == nil {
		t.Fatal("small image kept")
	}
}

func TestUnsupportedTypesGiveTheStub(t *testing.T) {
	jsonEq(t, View("vessel", parse(t, `{"id": 9, "name": "R"}`), nil, ""), `{"type": "vessel", "id": 9, "unsupported": true}`)
	jsonEq(t, View("my_generic", parse(t, `{}`), nil, ""), `{"type": "my_generic", "id": null, "unsupported": true}`)
	jsonEq(t, View("vessel", nil, nil, ""), `{"type": "vessel", "id": null, "unsupported": true}`)
	if !Supported("sample") || Supported("vessel") {
		t.Fatal("Supported")
	}
}

func TestMixtureAndPolymerUseTheStoredAmountOnly(t *testing.T) {
	data := with(load(t, "sample_v401.json"), "sample_type", "Mixture")
	model := SampleView(data, nil, "")
	amount := rows(t, model, "Amount (target)")
	eq(t, len(amount), 1)
	eq(t, amount["Mass"], [2]string{"1500", "mg"})
	if len(notes(model)) == 0 || hasSection(model, "Elemental composition") {
		t.Fatal("mixture note, no composition")
	}
	eq(t, model["subtitle"], any("TST-1"))
}

// -- the sample, ELN 3.1.x ----------------------------------------------------------

func TestSampleV312(t *testing.T) {
	model := SampleView(load(t, "sample_v312.json"), nil, "")
	eq(t, model["title"], any("Caffeine batch 2"))
	eq(t, model["subtitle"], any("TST-2 · C8H10N4O2"))
	sample := rows(t, model, "Sample")
	eq(t, sample["Anhydrous"], [2]string{"yes", ""})
	eq(t, sample["Labels"], [2]string{"Favourite", ""})
	eq(t, rows(t, model, "Molecule")["CAS"], [2]string{"58-08-2", ""})
	eq(t, rows(t, model, "Amount (target)")["Mass"], [2]string{"500", "mg"})
	real := rows(t, model, "Amount (real)")
	eq(t, real["Mass"], [2]string{"480", "mg"})
	eq(t, real["Volume"][1], "ml")
	eq(t, rows(t, model, "Purity and density")["Molarity"], [2]string{"0.1", "M"})
	physical := rows(t, model, "Physical properties")
	eq(t, physical["Melting point"], [2]string{"234 – 236", "°C"})
	eq(t, physical["Boiling point"], [2]string{"<178", "°C"})
	eq(t, physical["Flash point"], [2]string{"-", "°C"})
	other := rows(t, model, "Other fields")
	eq(t, len(other), 1)
	eq(t, other["lab_note"], [2]string{"keep dry", ""}) // private notes stay out
	solvents := section(t, model, "Solvents")
	equalStrings(t, tableColumns(solvents), []string{"Label", "Ratio", "Purity", "Vendor"})
	equalRows(t, solvents["rows"].([][]string), []string{"Acetonitrile", "3", "1", "Sigma"}, []string{"Water", "1", "", ""})
	eq(t, section(t, model, "Description")["text"], any("Bought from the shop.\nChecked by NMR."))
	equalStrings(t, tableRows(t, model, "Elemental composition")[0], []string{"C", "49.48 %", "49.3 %"})
	if !hasSection(model, "Chemical identifiers") {
		t.Fatal("identifiers")
	}
}

func TestOldSolventFormatsAndMissingKeysDoNotRaise(t *testing.T) {
	data := with(load(t, "sample_v312.json"), "solvent", parse(t, `{"label": "THF", "ratio": 1}`))
	equalRows(t, tableRows(t, SampleView(data, nil, ""), "Solvents"), []string{"THF", "1"})
	data["solvent"] = []any{"Hexane"}
	equalRows(t, tableRows(t, SampleView(data, nil, ""), "Solvents"), []string{"Hexane", ""})
	for _, key := range []string{"molecule", "xref", "stereo", "user_labels", "elemental_compositions", "solvent"} {
		for _, junk := range []any{"garbage", nil} {
			SampleView(with(load(t, "sample_v312.json"), key, junk), nil, "")
		}
	}
}

// -- shared builders --------------------------------------------------------------------

func TestFieldsTableTextAndImageSection(t *testing.T) {
	if Fields("T", nil) != nil {
		t.Fatal("no rows")
	}
	jsonEq(t, Fields("T", []Row{R("A", "", "g"), R("B", nil), R("C", 2.5, "g")}),
		`{"title": "T", "kind": "fields", "rows": [{"label": "C", "value": "2.5", "unit": "g"}]}`)
	jsonEq(t, Table("T", []string{"a", "b"}, [][]any{{"", ""}, {"x", 3}}, []Target{nil, {"type": "sample", "id": 1}}),
		`{"title": "T", "kind": "table", "columns": ["a", "b"], "rows": [["x", "3"]], "targets": [{"type": "sample", "id": 1}]}`)
	if _, has := Table("T", []string{"a"}, [][]any{{"x"}}, []Target{nil})["targets"]; has {
		t.Fatal("no targets key")
	}
	if Table("T", []string{"a"}, [][]any{{""}}, nil) != nil {
		t.Fatal("empty table")
	}
	if Text("T", "") != nil || Text("T", parse(t, `{"ops": [{"insert": "\n"}]}`)) != nil {
		t.Fatal("empty text")
	}
	jsonEq(t, Text("T", "a <b>"), `{"title": "T", "kind": "text", "text": "a <b>", "markup": "a &lt;b&gt;"}`)
	image := SVG("<svg/>")
	jsonEq(t, ImageSection("Scheme", &image), `{"title": "Scheme", "kind": "image", "image": {"mime": "image/svg+xml", "data": "<svg/>"}}`)
	if ImageSection("Scheme", nil) != nil || ImageSection("Scheme", &Image{Mime: "image/png"}) != nil {
		t.Fatal("no image")
	}
}

// pangoOK says the markup is well-formed (as a Pango parser needs it).
func pangoOK(markup string) bool {
	return wellFormed("<span>" + markup + "</span>")
}

// wellFormed checks tags nest and every & starts an entity.
func wellFormed(text string) bool {
	var stack []string
	for i := 0; i < len(text); {
		switch text[i] {
		case '<':
			end := strings.IndexByte(text[i:], '>')
			if end < 0 {
				return false
			}
			tag := text[i+1 : i+end]
			i += end + 1
			if strings.HasPrefix(tag, "/") {
				if len(stack) == 0 || stack[len(stack)-1] != tag[1:] {
					return false
				}
				stack = stack[:len(stack)-1]
			} else {
				stack = append(stack, strings.Fields(tag)[0])
			}
		case '&':
			end := strings.IndexByte(text[i:], ';')
			if end < 0 || end > 8 {
				return false
			}
			i += end + 1
		default:
			i++
		}
	}
	return len(stack) == 0
}

func TestDeltaMarkupInlineAttributesAndEscaping(t *testing.T) {
	delta := parse(t, `{"ops": [{"insert": "a<b> & "}, {"insert": "bold", "attributes": {"bold": true}},
		{"insert": " "}, {"insert": "both", "attributes": {"bold": true, "italic": true}},
		{"insert": " "}, {"insert": "u", "attributes": {"underline": true, "strike": true}},
		{"insert": "2", "attributes": {"script": "sub"}}, {"insert": "3", "attributes": {"script": "super"}},
		{"insert": "x", "attributes": {"code": true}}, {"insert": "\n"}]}`)
	markup := DeltaMarkup(delta)
	eq(t, markup, "a&lt;b&gt; &amp; <b>bold</b> <b><i>both</i></b> <u><s>u</s></u><sub>2</sub><sup>3</sup><tt>x</tt>")
	if !pangoOK(markup) {
		t.Fatal("not well-formed")
	}
	text, _ := json.Marshal(plain(delta))
	eq(t, DeltaMarkup(string(text)), markup) // JSON text of a delta
	eq(t, DeltaMarkup("plain <text> "), "plain &lt;text&gt;")
	eq(t, DeltaMarkup(nil), "")
	eq(t, DeltaMarkup(`{"ops": broken`), `{"ops": broken`)
	eq(t, DeltaMarkup(parse(t, `{"ops": []}`)), "")
	eq(t, DeltaMarkup(5), "5")
	eq(t, DeltaMarkup([]any{1.0}), "")
}

func TestDeltaMarkupLinksOnlyForSafeSchemes(t *testing.T) {
	ok := DeltaMarkup(parse(t, `{"ops": [{"insert": "ELN", "attributes": {"link": "https://x.org/?a=1&b=\"2\""}}, {"insert": "\n"}]}`))
	eq(t, ok, `<a href="https://x.org/?a=1&amp;b=&quot;2&quot;">ELN</a>`)
	if !pangoOK(ok) {
		t.Fatal("markup")
	}
	bad := DeltaMarkup(parse(t, `{"ops": [{"insert": "x", "attributes": {"link": "javascript:alert(1)"}}, {"insert": "\n"}]}`))
	eq(t, bad, "x")
}

func TestDeltaMarkupBlocks(t *testing.T) {
	delta := parse(t, `{"ops": [
		{"insert": "Title"}, {"insert": "\n", "attributes": {"header": 1}},
		{"insert": "para one\n\npara two\n"},
		{"insert": "first"}, {"insert": "\n", "attributes": {"list": "bullet"}},
		{"insert": "nested"}, {"insert": "\n", "attributes": {"list": "bullet", "indent": 1}},
		{"insert": "one"}, {"insert": "\n", "attributes": {"list": "ordered"}},
		{"insert": "two"}, {"insert": "\n", "attributes": {"list": "ordered"}},
		{"insert": {"image": "x.png"}}, {"insert": "text\n"},
		{"insert": "again"}, {"insert": "\n", "attributes": {"list": "ordered"}},
		{"insert": "\n\n"}]}`)
	markup := DeltaMarkup(delta)
	equalStrings(t, strings.Split(markup, "\n"), []string{"<b>Title</b>", "para one", "", "para two", "• first",
		"    • nested", "1. one", "2. two", "text", "1. again"})
	if !pangoOK(markup) {
		t.Fatal("markup")
	}
}

func TestDeltaMarkupNeverYieldsBrokenMarkup(t *testing.T) {
	nasty := parse(t, `{"ops": [{"insert": "<<&>>", "attributes": {"bold": true, "link": "mailto:a@b.c?x=<y>"}},
		{"insert": "\n"}, {"insert": 7}, {"insert": null}, "bare", {"attributes": {}}]}`)
	if !pangoOK(DeltaMarkup(nasty)) {
		t.Fatal(DeltaMarkup(nasty))
	}
}

// -- reaction ------------------------------------------------------------------------------

func TestReactionV401HeaderMaterialsAndOrder(t *testing.T) {
	model := view(t, "reaction", load(t, "reaction_v401.json"), map[string]Image{"scheme": scheme}, "https://eln/x")
	eq(t, model["type"], any("reaction"))
	eq(t, str(model["id"]), "51")
	eq(t, model["url"], any("https://eln/x"))
	eq(t, model["title"], any("Esterification M7"))
	eq(t, model["subtitle"], any("API-R51 · Running"))
	deepEq(t, model["image"], scheme)
	eq(t, len(notes(model)), 0)
	equalStrings(t, titles(model), []string{"Starting materials", "Reactants", "Solvents", "Products", "Conditions", "Reaction",
		"Description", "Purification", "Additional information for publication and purification details", "Safety", "TLC-Control"})
	start := section(t, model, "Starting materials")
	equalStrings(t, tableColumns(start), []string{"Label", "Name", "Ref", "T/R", "Mass", "Amount", "Equiv."})
	equalRows(t, start["rows"].([][]string), []string{"API-511-1", "Benzoic acid", "yes", "T", "1000 mg", "8.1886 mmol", "1"})
	jsonEq(t, start["targets"], `[{"type": "sample", "id": 576}]`)
	reactant := section(t, model, "Reactants")["rows"].([][]string)[0]
	equalStrings(t, reactant[:2], []string{"reactant", "Ethanol"})
	eq(t, reactant[len(reactant)-1], "2")
	eq(t, reactant[3], "754.4699 mg") // the target amount is 16.377 mmol
	product := section(t, model, "Products")
	columns := tableColumns(product)
	eq(t, columns[len(columns)-1], "Yield")
	row := product["rows"].([][]string)[0]
	equalStrings(t, row[len(row)-3:], []string{"600.698 mg", "4 mmol", "49 %"})
	eq(t, row[2], "R")
	jsonEq(t, product["targets"], `[{"type": "sample", "id": 579}]`)
	solvent := section(t, model, "Solvents")
	equalStrings(t, tableColumns(solvent), []string{"Label", "Name"})
	equalRows(t, solvent["rows"].([][]string), []string{"solvent", "Toluene"})
	eq(t, section(t, model, "Conditions")["text"], any("Reflux\nInert atmosphere"))
	reaction := rows(t, model, "Reaction")
	eq(t, reaction["Status"], [2]string{"Running", ""})
	eq(t, reaction["Temperature"], [2]string{"80", "°C"})
	eq(t, reaction["Time (duration)"], [2]string{"2 Hour(s)", ""})
	eq(t, reaction["Vessel size"], [2]string{"50", "ml"})
	eq(t, reaction["Type (Name Reaction)"][0], "namerxn:1.7.9")
	eq(t, reaction["Role"][0], "parts")
	for _, label := range []string{"pH", "Start"} {
		if _, has := reaction[label]; has {
			t.Fatal(label)
		}
	}
	deepEq(t, rows(t, model, "Purification"), map[string][2]string{"Purification": {"TLC, Filtration", ""}})
	deepEq(t, rows(t, model, "Safety"), map[string][2]string{"Dangerous products": {"Mutagenic", ""}})
	deepEq(t, rows(t, model, "TLC-Control"), map[string][2]string{"Solvents (parts)": {"EtOAc/Hex 1:4", ""}, "Rf-Value": {"0.45", ""}})
	eq(t, section(t, model, "Description")["markup"], any("Stir for **2 h**."))
}

func TestReactionV312(t *testing.T) {
	model := view(t, "reaction", load(t, "reaction_v312.json"), map[string]Image{"scheme": scheme}, "")
	eq(t, model["title"], any("Esterification v312"))
	eq(t, model["subtitle"], any("TST-R7 · Done"))
	deepEq(t, model["image"], scheme)
	equalStrings(t, titles(model), []string{"Starting materials", "Reactants", "Solvents", "Products", "Conditions",
		"Reaction", "Description", "Purification"}) // no dangerous products, TLC, observation
	reaction := rows(t, model, "Reaction")
	eq(t, reaction["Temperature"], [2]string{"25 ~ 80", "°C"})
	if _, has := reaction["Vessel size"]; has {
		t.Fatal("no vessel")
	}
	solvent := section(t, model, "Solvents")["rows"].([][]string)[0] // a solvent carries its amount in the old line
	eq(t, solvent[1], "Toluene")
	if !contains(solvent, "10 ml") {
		t.Fatal(solvent)
	}
	products := section(t, model, "Products")["rows"].([][]string)[0]
	eq(t, products[len(products)-1], "50 %")
	eq(t, section(t, model, "Description")["markup"], any("Stirred for <b>2 h</b>."))
	deepEq(t, rows(t, model, "Purification"), map[string][2]string{"Purification": {"TLC", ""}})
}

func TestReactionTemperaturePhAndPurificationForms(t *testing.T) {
	data := with(load(t, "reaction_v312.json"),
		"temperature", parse(t, `{"valueUnit": "°F", "userText": "reflux", "data": []}`),
		"ph_value", 7.25, "ph_operator", "<", "purification", []any{"TLC", "HPLC"}, "dangerous_products", "Mutagenic",
		"timestamp_start", "2026-05-05 10:00", "rf_value", 0.5)
	reaction := rows(t, View("reaction", data, nil, ""), "Reaction")
	eq(t, reaction["Temperature"], [2]string{"reflux", ""})
	eq(t, reaction["pH"], [2]string{"< 7.25", ""})
	eq(t, reaction["Start"][0], "2026-05-05 10:00")
	data["temperature"] = parse(t, `{"valueUnit": "°F", "userText": "21 ~ 25", "data": []}`)
	eq(t, rows(t, View("reaction", data, nil, ""), "Reaction")["Temperature"], [2]string{"21 ~ 25", "°F"})
	data["temperature"] = parse(t, `{"valueUnit": "K", "userText": "", "data": [{"value": "300"}, {"value": "300"}]}`)
	eq(t, rows(t, View("reaction", data, nil, ""), "Reaction")["Temperature"], [2]string{"300", "K"})
	model := View("reaction", data, nil, "")
	deepEq(t, rows(t, model, "Purification"), map[string][2]string{"Purification": {"TLC, HPLC", ""}})
	deepEq(t, rows(t, model, "Safety"), map[string][2]string{"Dangerous products": {"Mutagenic", ""}})
	deepEq(t, rows(t, model, "TLC-Control"), map[string][2]string{"Rf-Value": {"0.5", ""}})
}

func TestReactionEmptyAndOddValuesDoNotRaise(t *testing.T) {
	model := View("reaction", parse(t, `{"id": 1, "short_label": "R-1", "temperature": null, "vessel_size": null,
		"starting_materials": [{"id": "uuid", "short_label": "x"}, "junk", {}], "products": null, "variations": [1, 2], "status": null}`), nil, "")
	eq(t, model["title"], any("R-1"))
	eq(t, model["subtitle"], any("R-1"))
	if model["image"] != nil {
		t.Fatal("no image")
	}
	equalStrings(t, titles(model), []string{"Starting materials"})
	if _, has := section(t, model, "Starting materials")["targets"]; has { // a new sample has no numeric id yet
		t.Fatal("no targets")
	}
	equalStrings(t, notes(model), []string{"The reaction has 2 variations; they are not shown yet."})
	empty := View("reaction", parse(t, `{"id": 2}`), nil, "")
	eq(t, len(sectionsOfModel(empty)), 0)
	eq(t, empty["title"], any(""))
}

func TestImagesReachTheViewAndBigOnesAreLeftOut(t *testing.T) {
	data := load(t, "reaction_v312.json")
	deepEq(t, ImageRefs("reaction", data), map[string]string{"scheme": "/images/reactions/aa11.svg"})
	deepEq(t, ImageRefs("reaction", parse(t, `{}`)), map[string]string{})
	big := Image{Mime: ImageMIME, Data: strings.Repeat("x", MaxImageBytes+1)}
	model := View("reaction", data, map[string]Image{"scheme": big}, "")
	if model["image"] != nil {
		t.Fatal("big scheme")
	}
	equalStrings(t, notes(model), []string{"The scheme image is larger than 2 MB and is not shown."})
	deepEq(t, ImageRefs("sample", parse(t, `{"molecule": {"molecule_svg_file": "m.svg"}}`)), map[string]string{"image": "/images/molecules/m.svg"})
	deepEq(t, ImageRefs("sample", parse(t, `{"sample_svg_file": "s.svg"}`)), map[string]string{"image": "/images/samples/s.svg"})
	deepEq(t, View("sample", load(t, "sample_v401.json"), map[string]Image{"image": scheme}, "")["image"], scheme)
}

func TestSupportedFollowsTheAdapters(t *testing.T) {
	if !Supported("reaction") || Supported("vessel") {
		t.Fatal("Supported")
	}
	want := []string{"cell_line", "device_description", "reaction", "research_plan", "sample", "screen",
		"sequence_based_macromolecule_sample", "wellplate"}
	equalStrings(t, SupportedTypes(), want)
}

// The linked-view mention takes the short label and the name of the model, not the class version.
func TestEveryModelNamesItsShortLabelAndNameForTheMention(t *testing.T) {
	data := parse(t, `{"id": 7, "short_label": "TRY-7", "name": "Run 7", "element_klass": {"label": "Tryout", "version": "1.2"},
		"properties": {"layers": {"one": {"key": "one", "label": "One", "position": 1, "fields": [
			{"type": "text", "field": "f", "label": "F", "value": "x", "position": 1}]}}}}`)
	model := View("try", data, nil, "")
	eq(t, model["short_label"], any("TRY-7"))
	eq(t, model["name"], any("Run 7"))
	short, name := model["short_label"].(string), model["name"].(string)
	item := detailslogic.Item{Type: "try", ID: 7.0, Collection: "A/B", CollectionID: 3.0}
	text := detailslogic.LinkedMention(item, detailslogic.Model{Title: model["title"].(string), Subtitle: model["subtitle"].(string),
		ShortLabel: &short, Name: &name})
	if !strings.Contains(text, "TRY-7") || !strings.Contains(text, "Run 7") || strings.Contains(text, "1.2") {
		t.Fatal(text)
	}
	// a stub model has neither
	stub := View("vessel", parse(t, `{"id": 1}`), nil, "")
	if _, has := stub["short_label"]; has {
		t.Fatal("stub has no short_label")
	}
}

func TestMainDispatchAddsShortLabelAndNameEverywhere(t *testing.T) {
	for _, c := range []struct{ typ, file string }{{"sample", "sample_v401.json"}, {"reaction", "reaction_v401.json"},
		{"wellplate", "wellplate_v401.json"}, {"screen", "screen_v401.json"}, {"research_plan", "research_plan_v401.json"}} {
		data := load(t, c.file)
		model := View(c.typ, data, nil, "")
		eq(t, model["short_label"], any(strOr(data["short_label"])))
		if model["name"] == "" && model["title"] != "" {
			t.Errorf("%s: name should fall back to the title", c.typ)
		}
	}
}
