package views

import (
	"fmt"
	"strings"
)

var materialGroups = []struct{ role, title string }{
	{"starting_materials", "Starting materials"}, {"reactants", "Reactants"}, {"solvents", "Solvents"},
	{"products", "Products"}, {"purification_solvents", "Purification solvents"},
}

// listText is purification / dangerous_products: a list (ELN 4) or text (ELN 3.1).
func listText(value any) string {
	if items, ok := value.([]any); ok {
		var parts []string
		for _, item := range items {
			if text := pyStrip(str(item)); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ", ")
	}
	return textOf(value)
}

func materialName(data map[string]any) string {
	molecule := dict(data["molecule"])
	hash := dict(data["molecule_name_hash"])
	for _, candidate := range []any{data["name"], data["external_label"], get(hash, "label"), data["showed_name"],
		get(molecule, "iupac_name")} {
		if truthy(candidate) && pyStrip(str(candidate)) != "" {
			return pyStrip(str(candidate))
		}
	}
	return ""
}

// materialKind is Sample.js defaultAmountType: the target amount until a real one is set.
func materialKind(data map[string]any) string {
	if _, ok := nonZero(data["target_amount_value"]); ok {
		if _, real := nonZero(data["real_amount_value"]); !real {
			return "target"
		}
	}
	return "real"
}

func materialRow(data map[string]any, product bool) map[string]string {
	kind := materialKind(data)
	value, ok, unit := storedAmount(data, kind)
	cells := map[string]string{"Label": textOf(data["short_label"]), "Name": materialName(data), "Ref": "",
		"T/R": "", "Mass": "", "Volume": "", "Amount": "", "Equiv.": "", "Yield": ""}
	if truthy(data["reference"]) {
		cells["Ref"] = "yes"
	}
	if ok && value != 0 {
		if kind == "target" {
			cells["T/R"] = "T"
		} else {
			cells["T/R"] = "R"
		}
		metrics := metricsOf(data)
		derived := derivedAmounts(data, value, unit)
		for _, entry := range []struct {
			key, column string
			prefix      rune
		}{{"g", "Mass", metrics[0]}, {"l", "Volume", metrics[3]}, {"mol", "Amount", metrics[2]}} {
			v, has := derived.pick(entry.key)
			numberText, shown := scaled(v, has, entry.key, entry.prefix, precision[entry.key])
			if numberText != "" {
				cells[entry.column] = numberText + " " + shown
			}
		}
	}
	if equivalent, ok := nonZero(data["equivalent"]); ok {
		if product { // the stored equivalent of a product is its yield (a fraction)
			cells["Yield"] = FmtNumber(equivalent*100, 0) + " %"
		} else {
			cells["Equiv."] = FmtNumber(equivalent, 4)
		}
	}
	return cells
}

func materialsTable(title string, materials any, product bool) Section {
	all, ok := materials.([]any)
	if !ok {
		return nil
	}
	var items []map[string]any
	for _, item := range all {
		if m := dict(item); m != nil {
			items = append(items, m)
		}
	}
	rows := make([]map[string]string, len(items))
	for i, item := range items {
		rows[i] = materialRow(item, product)
	}
	last := "Equiv."
	if product {
		last = "Yield"
	}
	var columns []string
	for _, column := range []string{"Label", "Name", "Ref", "T/R", "Mass", "Volume", "Amount", last} {
		keep := column == "Label" || column == "Name"
		for _, row := range rows {
			if row[column] != "" {
				keep = true
			}
		}
		if keep {
			columns = append(columns, column)
		}
	}
	targets := make([]Target, len(items))
	for i, item := range items {
		if _, ok := intValue(item["id"]); ok { // isinstance(x, int): a bool counts
			targets[i] = Target{"type": "sample", "id": plain(item["id"])}
		}
	}
	cells := make([][]any, len(rows))
	for i, row := range rows {
		cells[i] = make([]any, len(columns))
		for j, column := range columns {
			cells[i][j] = row[column]
		}
	}
	return Table(title, columns, cells, targets)
}

func sbmmTable(data map[string]any) Section {
	var rows [][]any
	var targets []Target
	for _, item := range list(data["reactant_sbmm_samples"]) {
		m := dict(item)
		if m == nil {
			continue
		}
		rows = append(rows, []any{textOf(m["short_label"]), textOf(m["name"])})
		if _, ok := intValue(m["id"]); ok {
			targets = append(targets, Target{"type": "sequence_based_macromolecule_sample", "id": plain(m["id"])})
		} else {
			targets = append(targets, nil)
		}
	}
	return Table("Macromolecule reactants", []string{"Label", "Name"}, rows, targets)
}

// temperature is Reaction.js temperature_display(_with_unit): the user's text,
// else the lowest ~ highest value of the chart; a unit only for numbers.
func temperature(data map[string]any) (string, string) {
	t := dict(data["temperature"])
	unit := strOr(get(t, "valueUnit"), "°C")
	user := pyStrip(strOr(get(t, "userText")))
	if user != "" {
		numeric := true
		for _, part := range strings.Split(user, "~") {
			if _, ok := number(pyStrip(part)); !ok {
				numeric = false
			}
		}
		if numeric {
			return user, unit
		}
		return user, "" // "reflux" has no unit
	}
	var values []float64
	for _, point := range list(get(t, "data")) {
		if m := dict(point); m != nil {
			if v, ok := number(m["value"]); ok {
				values = append(values, v)
			}
		}
	}
	if len(values) == 0 {
		return "", ""
	}
	low, high := values[0], values[0]
	for _, v := range values {
		low, high = min(low, v), max(high, v)
	}
	if low == high {
		return FmtNumber(low, 4), unit
	}
	return FmtNumber(low, 4) + " ~ " + FmtNumber(high, 4), unit
}

func duration(data map[string]any) string {
	if d := textOf(data["duration"]); d != "" {
		return d
	}
	display := dict(data["durationDisplay"])
	value := textOf(get(display, "dispValue"))
	if value == "" {
		return ""
	}
	return pyStrip(value + " " + strOr(get(display, "dispUnit")))
}

func ph(data map[string]any) string {
	value := FmtNumber(data["ph_value"], 2)
	if value == "" {
		return ""
	}
	operator := strOr(data["ph_operator"], "=")
	if operator == "=" {
		return value
	}
	return operator + " " + value
}

func vessel(data map[string]any) (string, string) {
	v := dict(data["vessel_size"])
	amount := FmtNumber(get(v, "amount"), 4)
	if n, ok := number(get(v, "amount")); amount != "" && ok && n != 0 {
		return amount, strOr(get(v, "unit"), "ml")
	}
	return "", ""
}

func reactionTitle(data map[string]any) string {
	if name := pyStrip(strOr(data["name"])); name != "" {
		return name
	}
	return pyStrip(strOr(data["short_label"]))
}

// ReactionView is the view model of a reaction; the scheme is images["scheme"].
// The variations are only counted.
func ReactionView(data map[string]any, images map[string]Image, url string) Model {
	notes := []string{}
	shortLabel := pyStrip(strOr(data["short_label"]))
	status := pyStrip(strOr(data["status"]))
	temp, tempUnit := temperature(data)
	vesselSize, vesselUnit := vessel(data)
	rfValue := data["rf_value"]
	var sections []Section
	for _, group := range materialGroups {
		if group.role != "purification_solvents" {
			sections = append(sections, materialsTable(group.title, data[group.role], group.role == "products"))
		}
	}
	rf := rfValue
	if f, ok := number(rfValue); ok && f == 0 {
		rf = "" // a new reaction stores 0.0
	}
	sections = append(sections,
		sbmmTable(data),
		Text("Conditions", strOr(data["conditions"])),
		Fields("Reaction", []Row{
			R("Status", status),
			R("Type (Name Reaction)", data["rxno"]),
			R("Role", data["role"]),
			R("Temperature", temp, tempUnit),
			R("Time (duration)", duration(data)),
			R("Start", data["timestamp_start"]),
			R("Stop", data["timestamp_stop"]),
			R("pH", ph(data)),
			R("Vessel size", vesselSize, vesselUnit),
			R("Labels", userLabels(data)),
		}),
		Text("Description", data["description"]),
		Fields("Purification", []Row{R("Purification", listText(data["purification"]))}),
		materialsTable("Purification solvents", data["purification_solvents"], false),
		Text("Additional information for publication and purification details", data["observation"]),
		Fields("Safety", []Row{R("Dangerous products", listText(data["dangerous_products"]))}),
		Fields("TLC-Control", []Row{R("Solvents (parts)", data["tlc_solvents"]), R("Rf-Value", rf)}),
		Text("TLC-Description", data["tlc_description"]),
	)
	if variations, ok := data["variations"].([]any); ok && len(variations) > 0 {
		plural := "s"
		if len(variations) == 1 {
			plural = ""
		}
		notes = append(notes, fmt.Sprintf("The reaction has %d variation%s; they are not shown yet.", len(variations), plural))
	}
	var subtitleParts []string
	for _, part := range []string{shortLabel, status} {
		if part != "" {
			subtitleParts = append(subtitleParts, part)
		}
	}
	return Model{"type": "reaction", "id": plain(data["id"]), "updated_at": strOr(data["updated_at"]),
		"title": reactionTitle(data), "subtitle": strings.Join(subtitleParts, " · "), "url": url,
		"image":    imageOrNil(modelImage(imagePtr(images, "scheme"), &notes, imageNames["reaction"])),
		"sections": presentSections(sections...), "notes": notes}
}

// reactionImages is the scheme the ELN stored (`reaction_svg_file`).
func reactionImages(data map[string]any) map[string]string {
	if name := data["reaction_svg_file"]; truthy(name) {
		return map[string]string{"scheme": "/images/reactions/" + str(name)}
	}
	return map[string]string{}
}
