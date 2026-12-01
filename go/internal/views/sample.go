package views

import (
	"fmt"
	"strings"
)

// Web client: the numInput precisions of the amounts (Sample.js).
var precision = map[string]int{"g": 4, "l": 5, "mol": 4}

// prefixes are the metric prefix letters of Sample.metrics: factor and symbol.
var prefixes = map[rune]struct {
	factor float64
	symbol string
}{'m': {1e3, "m"}, 'u': {1e6, "µ"}, 'n': {1.0, ""}}

func sampleTitle(data map[string]any) string {
	name := strOr(data["name"], data["showed_name"])
	molecule := dict(data["molecule"])
	if pyStrip(name) == "" {
		name = strOr(get(molecule, "iupac_name"))
	}
	return pyStrip(name)
}

// formula is Sample.js molecule_formula.
func formula(data, molecule map[string]any) string {
	if truthy(data["decoupled"]) {
		return pyStrip(strOr(data["sum_formula"]))
	}
	if eqStr(data["sample_type"], "Mixture") {
		return "mixture structure"
	}
	return pyStrip(strOr(molecule["sum_formular"], molecule["sum_formula"]))
}

// molecularWeight is Sample.js molecule_molecular_weight.
func molecularWeight(data, molecule map[string]any) (float64, bool) {
	if truthy(data["decoupled"]) {
		return nonZero(data["molecular_mass"])
	}
	return nonZero(molecule["molecular_weight"])
}

func storedAmount(data map[string]any, kind string) (float64, bool, string) {
	value, ok := number(data[kind+"_amount_value"])
	unit := strOr(data[kind+"_amount_unit"], "g")
	return value, ok, unit
}

type amounts struct {
	g, l, mol  float64
	hasG, hasL bool
	hasMol     bool
}

// derivedAmounts are the mass (g), volume (l) and substance amount (mol) of a
// stored amount as the web client derives them (Sample.js convertToGram /
// convertGramToUnit, ordinary samples; no gas, feedstock, mixture or polymer).
func derivedAmounts(data map[string]any, value float64, unit string) amounts {
	molecule := dict(data["molecule"])
	mw, hasMW := molecularWeight(data, molecule)
	purity, ok := nonZero(data["purity"])
	if !ok {
		purity = 1.0
	}
	density, _ := nonZero(data["density"])
	molarity, _ := nonZero(data["molarity_value"])
	hasMolarity := molarity > 0 && density == 0
	hasDensity := density > 0 && molarity == 0
	var out amounts
	if eqStr(data["sample_type"], "Mixture") || truthy(data["residues"]) || truthy(data["_contains_residues"]) {
		v := value
		if unit == "mg" {
			v = value / 1000.0
		}
		switch unit {
		case "l":
			out.l, out.hasL = v, true
		case "mol":
			out.mol, out.hasMol = v, true
		default:
			out.g, out.hasG = v, true
		}
		return out
	}
	var gram float64
	hasGram := true
	switch unit {
	case "g":
		gram = value
	case "mg":
		gram = value / 1000.0
	case "l":
		out.l, out.hasL = value, true
		switch {
		case hasMolarity && hasMW:
			gram = value * molarity * mw
		case hasDensity:
			gram = value * density * 1000
		default:
			hasGram = false
		}
	case "mol":
		out.mol, out.hasMol = value, true
		if hasMW {
			gram = (value / purity) * mw
		} else {
			hasGram = false
		}
	default:
		gram = value
	}
	if !hasGram {
		return out
	}
	out.g, out.hasG = gram, true
	if !out.hasL {
		switch {
		case hasMolarity && hasMW:
			out.l, out.hasL = (gram*purity)/(molarity*mw), true
		case hasDensity:
			out.l, out.hasL = gram/(density*1000), true
		}
	}
	if !out.hasMol && hasMW {
		if hasMolarity && out.hasL {
			out.mol = out.l * molarity
		} else {
			out.mol = (gram * purity) / mw
		}
		out.hasMol = true
	}
	return out
}

func (a amounts) pick(key string) (float64, bool) {
	switch key {
	case "g":
		return a.g, a.hasG
	case "l":
		return a.l, a.hasL
	}
	return a.mol, a.hasMol
}

func scaled(value float64, ok bool, unit string, prefix rune, digits int) (string, string) {
	if !ok {
		return "", ""
	}
	p, found := prefixes[prefix]
	if !found {
		p = prefixes['m']
	}
	return FmtNumber(value*p.factor, digits), p.symbol + unit
}

// metricsOf is the prefix letters of `metrics` ("mmmm" unless it has at least four).
func metricsOf(data map[string]any) []rune {
	metrics := []rune(strOr(data["metrics"], "mmmm"))
	if len(metrics) > 3 {
		return metrics
	}
	return []rune("mmmm")
}

func amountRows(data map[string]any, kind string) []Row {
	value, ok, unit := storedAmount(data, kind)
	if !ok || value == 0 {
		return nil
	}
	metrics := metricsOf(data)
	derived := derivedAmounts(data, value, unit)
	var rows []Row
	for _, entry := range []struct {
		key, label string
		prefix     rune
	}{{"g", "Mass", metrics[0]}, {"l", "Volume", metrics[3]}, {"mol", "Amount of substance", metrics[2]}} {
		v, has := derived.pick(entry.key)
		numberText, shownUnit := scaled(v, has, entry.key, entry.prefix, precision[entry.key])
		rows = append(rows, R(entry.label, numberText, shownUnit))
	}
	return rows
}

// rangeText is melting_point/boiling_point: "121.0..123.0" (Postgres range as
// text) or the *_lowerbound/_upperbound pair; the web client shows `lower – upper`.
func rangeText(data map[string]any, field string) string {
	xref := dict(data["xref"])
	if label := get(xref, field+"_label"); truthy(label) {
		return str(label)
	}
	lower := data[field+"_lowerbound"]
	upper := data[field+"_upperbound"]
	raw := data[field]
	if lower == nil && upper == nil {
		if text, ok := raw.(string); ok && strings.Contains(text, "..") {
			low, high, _ := strings.Cut(strings.ReplaceAll(text, "...", ".."), "..")
			lower, upper = low, high
		} else if raw != nil && !eqStr(raw, "") {
			lower, upper = raw, raw
		}
	}
	lowN, hasLow := number(lower)
	highN, hasHigh := number(upper)
	switch {
	case !hasLow && !hasHigh:
		return ""
	case !hasLow:
		return "<" + FmtNumber(highN, 4)
	case !hasHigh || highN == lowN:
		return FmtNumber(lowN, 4)
	}
	return FmtNumber(lowN, 4) + " – " + FmtNumber(highN, 4)
}

// flashPoint is xref.flash_point = {"value", "unit"} (the web client defaults to °C).
func flashPoint(value any) (string, string) {
	if m := dict(value); m != nil {
		return FmtNumber(m["value"], 4), strOr(m["unit"], "°C")
	}
	return FmtNumber(value, 4), "°C"
}

func yes(value any) string {
	if b, ok := value.(bool); ok && b {
		return "yes"
	}
	return ""
}

func solventSection(data map[string]any) Section {
	var solvents []any
	switch x := data["solvent"].(type) {
	case map[string]any:
		solvents = []any{x}
	case []any:
		solvents = x
	default:
		return nil
	}
	var entries []map[string]any
	for _, item := range solvents {
		if !truthy(item) {
			continue
		}
		if m := dict(item); m != nil {
			entries = append(entries, m)
		} else {
			entries = append(entries, map[string]any{"label": str(item)})
		}
	}
	if len(entries) == 0 {
		return nil
	}
	mixture := eqStr(data["sample_type"], "Mixture")
	columns := []string{"Label"}
	hasVolume := false
	for _, item := range entries {
		if v, ok := number(item["amount_l"]); ok && v != 0 {
			hasVolume = true
		}
	}
	if mixture && hasVolume {
		columns = append(columns, "Volume")
	}
	columns = append(columns, "Ratio")
	anyPurity, anyVendor := false, false
	for _, item := range entries {
		if p := item["purity"]; p != nil && !eqStr(p, "") {
			anyPurity = true
		}
		if truthy(item["vendor"]) {
			anyVendor = true
		}
	}
	if anyPurity {
		columns = append(columns, "Purity")
	}
	if anyVendor {
		columns = append(columns, "Vendor")
	}
	var rows [][]any
	for _, item := range entries {
		cells := map[string]string{"Label": textOf(item["label"]), "Ratio": textOf(item["ratio"]),
			"Purity": textOf(item["purity"]), "Vendor": textOf(item["vendor"]), "Volume": ""}
		if liters, ok := number(item["amount_l"]); ok && liters != 0 {
			cells["Volume"] = FmtNumber(liters*1000, 3) + " ml"
		}
		row := make([]any, len(columns))
		for i, column := range columns {
			row[i] = cells[column]
		}
		rows = append(rows, row)
	}
	return Table("Solvents", columns, rows, nil)
}

// compositionSection is the elemental composition (calculated from the formula, found by analysis).
func compositionSection(data map[string]any) Section {
	var found, calculated map[string]any
	for _, item := range list(data["elemental_compositions"]) {
		m := dict(item)
		if m == nil || dict(m["data"]) == nil {
			continue
		}
		switch {
		case eqStr(m["composition_type"], "found"):
			found = dict(m["data"])
		case eqStr(m["composition_type"], "formula"):
			calculated = dict(m["data"])
		}
	}
	elements := keysOf(calculated)
	for _, element := range keysOf(found) {
		if _, in := calculated[element]; !in {
			elements = append(elements, element)
		}
	}
	var rows [][]any
	for _, element := range elements {
		row := []any{element, "", ""}
		if truthy(calculated[element]) {
			row[1] = textOf(calculated[element]) + " %"
		}
		if truthy(found[element]) {
			row[2] = textOf(found[element]) + " %"
		}
		rows = append(rows, row)
	}
	return Table("Elemental composition", []string{"Element", "Calculated", "Found"}, rows, nil)
}

// xrefKnown are the keys of `xref` the web client shows in its own field (or not at all).
var xrefKnown = map[string]bool{"cas": true, "optical_rotation": true, "rfvalue": true, "rfsovents": true,
	"supplier": true, "private_notes": true, "color": true, "moisture": true, "particle_size": true,
	"physical_state": true, "form": true, "solubility": true, "refractive_index": true, "flash_point": true,
	"inventory_label": true, "melting_point_decomposed": true}

func customFields(xref map[string]any) []Row {
	var rows []Row
	for _, key := range keysOf(xref) {
		value := xref[key]
		if xrefKnown[key] || strings.HasSuffix(key, "_label") || isDict(value) || isList(value) {
			continue
		}
		rows = append(rows, R(key, value))
	}
	return rows
}

func isList(v any) bool { _, ok := v.([]any); return ok }

func capitalize(text string) string {
	if text == "" {
		return ""
	}
	runes := []rune(strings.ToLower(text))
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

// SampleView is the view model of a sample. image is its structure drawing (or nil).
func SampleView(data map[string]any, image *Image, url string) Model {
	molecule := dict(data["molecule"])
	xref := dict(data["xref"])
	stereo := dict(data["stereo"])
	mixture := eqStr(data["sample_type"], "Mixture")
	notes := []string{}
	formulaText := formula(data, molecule)
	mw, hasMW := molecularWeight(data, molecule)
	var exact float64
	var hasExact bool
	if !truthy(data["decoupled"]) {
		exact, hasExact = number(molecule["exact_molecular_weight"])
	}
	shortLabel := pyStrip(strOr(data["short_label"]))

	moleculeName := ""
	if hash := dict(data["molecule_name_hash"]); hash != nil {
		moleculeName = strOr(hash["label"], hash["value"])
	}
	if moleculeName == "" {
		moleculeName = strOr(molecule["iupac_name"])
	}

	cas := pyStrip(strOr(xref["cas"]))
	if cas == "" {
		if cases, ok := molecule["cas"].([]any); ok {
			var parts []string
			for _, item := range cases {
				if truthy(item) {
					parts = append(parts, str(item))
				}
			}
			cas = strings.Join(parts, ", ")
		}
	}

	inventory := any("")
	if truthy(data["inventory_sample"]) {
		inventory = xref["inventory_label"]
	}
	mwText, exactText := "", ""
	if hasMW {
		mwText = FmtNumber(mw, MWDigits)
	}
	if hasExact && exact != 0 {
		exactText = FmtNumber(exact, MWDigits)
	}
	melting := rangeText(data, "melting_point")
	if truthy(xref["melting_point_decomposed"]) && rangeText(data, "melting_point") == "" {
		melting = "Decomposed"
	}
	flashValue, flashUnit := flashPoint(xref["flash_point"])
	density := ""
	if d, ok := number(data["density"]); ok && d > 0 {
		density = FmtNumber(data["density"], 5)
	}
	molarityText := ""
	if m, ok := number(data["molarity_value"]); ok && m > 0 {
		molarityText = FmtNumber(data["molarity_value"], 5)
	}
	inchikey := molecule["inchikey"]
	if eqStr(inchikey, "DUMMY") {
		inchikey = ""
	}

	sections := []Section{
		Fields("Sample", []Row{
			R("Sample type", data["sample_type"]),
			R("Molecule name", moleculeName),
			R("Sample name", data["name"]),
			R("Stereo abs", stereo["abs"]),
			R("Stereo rel", stereo["rel"]),
			R("Short label", shortLabel),
			R("External label", data["external_label"]),
			R("Inventory label", inventory),
			R("Location", data["location"]),
			R("Anhydrous", yes(data["dry_solvent"])),
			R("Decoupled", yes(data["decoupled"])),
			R("Labels", userLabels(data)),
		}),
		Fields("Molecule", []Row{
			R("Sum formula", formulaText),
			R("Molecular mass", mwText, "g/mol"),
			R("Exact mass", exactText, "g/mol"),
			R("CAS", cas),
		}),
		Fields("Amount (target)", amountRows(data, "target")),
		Fields("Amount (real)", amountRows(data, "real")),
		Fields("Purity and density", []Row{
			R("Purity/Concentration", FmtNumber(data["purity"], 5)),
			R("Density", density, "g/ml"),
			R("Molarity", molarityText, strOr(data["molarity_unit"], "M")),
		}),
		Fields("Physical properties", []Row{
			R("Form", xref["form"]),
			R("Color", xref["color"]),
			R("Soluble in", xref["solubility"]),
			R("Moisture", FmtNumber(xref["moisture"], 4), "%"),
			R("Particle size", FmtNumber(xref["particle_size"], 4), "µm"),
			R("Physical state", capitalize(strOr(xref["physical_state"]))),
			R("Melting point", melting, "°C"),
			R("Boiling point", rangeText(data, "boiling_point"), "°C"),
			R("Flash point", flashValue, flashUnit),
			R("Refractive index", xref["refractive_index"]),
		}),
		Fields("Other fields", customFields(xref)),
		solventSection(data),
		Text("Description", data["description"]),
		Fields("Chemical identifiers", []Row{
			R("InChIKey", inchikey),
			R("InChI", molecule["inchistring"]),
			R("Canonical SMILES", molecule["cano_smiles"]),
		}),
	}
	if !mixture && formulaText != "" {
		sections = append(sections, compositionSection(data))
	}
	if mixture {
		notes = append(notes, "The components of a mixture are not shown yet.")
	}
	var subtitleParts []string
	if shortLabel != "" {
		subtitleParts = append(subtitleParts, shortLabel)
	}
	if !mixture && formulaText != "" {
		subtitleParts = append(subtitleParts, formulaText)
	}
	return Model{"type": "sample", "id": plain(data["id"]), "updated_at": strOr(data["updated_at"]),
		"title": sampleTitle(data), "subtitle": strings.Join(subtitleParts, " · "), "url": url,
		"image": imageOrNil(modelImage(image, &notes, "structure")), "sections": presentSections(sections...),
		"notes": notes}
}

func sampleImages(data map[string]any) map[string]string {
	if truthy(data["sample_svg_file"]) {
		return map[string]string{"image": "/images/samples/" + str(data["sample_svg_file"])}
	}
	if file := get(dict(data["molecule"]), "molecule_svg_file"); truthy(file) {
		return map[string]string{"image": "/images/molecules/" + str(file)}
	}
	return map[string]string{}
}

var _ = fmt.Sprint
