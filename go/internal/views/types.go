package views

import (
	"fmt"
	"sort"
	"strings"
)

// Limits and paths of element_types.py.
const (
	MaxTableRows    = 200                                          // a wellplate may have 10 000 wells
	attachmentImage = "/api/v1/attachments/image/-1?identifier=%s" // ResearchPlanDetailsFieldImage.js
	legacyImage     = "/images/research_plans/%s"
)

// ts is element_types._s: numbers without trailing zeros, booleans as yes/no, lists joined, None "".
func ts(value any, digits ...int) string {
	d := MWDigits
	if len(digits) > 0 {
		d = digits[0]
	}
	switch x := value.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "yes"
		}
		return "no"
	case []any:
		var parts []string
		for _, item := range x {
			if part := ts(item, d); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		return ""
	case string:
		return pyStrip(x)
	}
	if _, isNum, _ := numberKind(value); isNum {
		return FmtNumber(value, d)
	}
	return pyStrip(str(value))
}

func wrap(typ string, data map[string]any, url, title, subtitle string, sections []Section, notes []string) Model {
	if notes == nil {
		notes = []string{}
	}
	return Model{"type": typ, "id": plain(data["id"]), "updated_at": strOr(data["updated_at"]), "title": title,
		"subtitle": subtitle, "url": url, "image": nil, "sections": presentSections(sections...), "notes": notes}
}

func join(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " · ")
}

func target(typ string, id any) Target {
	if id == nil {
		return nil
	}
	return Target{"type": typ, "id": plain(id)}
}

func capRows(rows [][]any, targets []Target, notes *[]string, what string) ([][]any, []Target) {
	if len(rows) > MaxTableRows {
		*notes = append(*notes, fmt.Sprintf("Only the first %d of %d %s are shown.", MaxTableRows, len(rows), what))
		return rows[:MaxTableRows], targets[:MaxTableRows]
	}
	return rows, targets
}

func dicts(v any) []map[string]any {
	var out []map[string]any
	for _, item := range list(v) {
		if m := dict(item); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// -- research plan ---------------------------------------------------------------

// rpImagePath is ResearchPlanDetailsFieldImage.generateSrcOfImage: a public name
// with a dot is a legacy file below /images/research_plans, else an attachment.
func rpImagePath(value map[string]any) string {
	name := strOr(value["public_name"])
	if name == "" || strings.HasPrefix(name, "blob") {
		return ""
	}
	if strings.Contains(name, ".") {
		return fmt.Sprintf(legacyImage, name)
	}
	return fmt.Sprintf(attachmentImage, name)
}

func researchPlanImageRefs(data map[string]any) map[string]string {
	refs := map[string]string{}
	for _, field := range list(data["body"]) {
		m := dict(field)
		if m == nil || m["id"] == nil {
			continue
		}
		value := dict(m["value"])
		var path string
		switch {
		case eqStr(m["type"], "image"):
			path = rpImagePath(value)
		case eqStr(m["type"], "ketcher") && truthy(value["svg_file"]):
			path = fmt.Sprintf(legacyImage, str(value["svg_file"])) // ResearchPlanDetailsFieldKetcher.js
		default:
			continue
		}
		if path != "" {
			refs["body:"+str(m["id"])] = path
		}
	}
	return refs
}

func rpCell(value any) string {
	if b, ok := value.(bool); ok && !b {
		return "" // an unchecked box is an empty cell
	}
	return ts(value)
}

// rpTable is a body table: columns (headerName, field/colId) and rows by field.
func rpTable(value map[string]any, title string) Section {
	columns := dicts(value["columns"])
	keys := make([]string, len(columns))
	names := make([]string, len(columns))
	for i, column := range columns {
		keys[i] = strOr(column["field"], column["colId"])
		names[i] = strOr(column["headerName"], keys[i])
	}
	var rows [][]any
	for _, row := range list(value["rows"]) {
		cells := make([]any, len(keys))
		for i, key := range keys {
			cells[i] = rpCell(get(dict(row), key))
		}
		rows = append(rows, cells)
	}
	if len(columns) == 0 {
		return nil
	}
	return Table(title, names, rows, nil)
}

// ResearchPlanView is the view model of a research plan.
func ResearchPlanView(data map[string]any, images map[string]Image, url string) Model {
	notes := []string{}
	var sections []Section
	counts := map[string]int{}
	titleOf := func(kind string, field map[string]any, def string) string {
		counts[kind]++
		title := def
		if kind == "richtext" {
			title = strOr(field["title"], def)
		}
		if counts[kind] == 1 || kind == "richtext" {
			return title
		}
		return fmt.Sprintf("%s %d", title, counts[kind])
	}
	refs := researchPlanImageRefs(data)
	for _, item := range list(data["body"]) {
		field := dict(item)
		if field == nil {
			continue
		}
		kind, value := field["type"], field["value"]
		switch {
		case eqStr(kind, "richtext"):
			sections = append(sections, Text(titleOf("richtext", field, "Text"), value))
		case eqStr(kind, "table"):
			sections = append(sections, rpTable(dict(value), titleOf("table", field, "Table")))
		case eqStr(kind, "image") || eqStr(kind, "ketcher"):
			name := kind.(string)
			key := "body:" + strOrNone(field["id"])
			def := "Structure"
			if name == "image" {
				def = "Image"
			}
			title := titleOf(name, field, def)
			if name == "image" && truthy(dict(value)["file_name"]) {
				title = title + ": " + str(dict(value)["file_name"])
			}
			if image, ok := images[key]; ok {
				sections = append(sections, ImageSection(title, &image))
			} else if _, has := refs[key]; has {
				notes = append(notes, title+" could not be loaded and is not shown.")
			}
		case eqStr(kind, "sample") || eqStr(kind, "reaction"):
			name := kind.(string)
			id := dict(value)[name+"_id"]
			if id != nil {
				label := capitalize(name)
				sections = append(sections, Table(titleOf(name, field, label), []string{label},
					[][]any{{name + " id " + ts(id)}}, []Target{target(name, id)}))
			}
		case truthy(kind):
			notes = append(notes, fmt.Sprintf("A field of type \"%s\" is not shown yet.", str(kind)))
		}
	}
	var wellRows [][]any
	var wellTargets []Target
	for _, well := range dicts(data["wellplates"]) {
		wellRows = append(wellRows, []any{ts(well["name"]), ts(well["short_label"])})
		wellTargets = append(wellTargets, target("wellplate", well["id"]))
	}
	sections = append(sections, Table("Wellplates", []string{"Name", "Short label"}, wellRows, wellTargets))
	shortLabel := ts(data["short_label"])
	head := Fields("Research plan", []Row{R("Labels", userLabels(data))})
	title := ts(data["name"])
	if title == "" {
		title = shortLabel
	}
	return wrap("research_plan", data, url, title, join(shortLabel), append([]Section{head}, sections...), notes)
}

// strOrNone is f"{value}" (None gives "None").
func strOrNone(v any) string { return str(v) }

// -- wellplate ----------------------------------------------------------------------

// RowLabel is Wellplate.rowLabel: 1 = A ... 26 = Z, 27 = AA ... (0 or less: "").
func RowLabel(index int) string {
	label := ""
	for index > 0 {
		index--
		label = string(rune('A'+index%26)) + label
		index /= 26
	}
	return label
}

// WellPosition is Well.alphanumericPosition: row letter(s) of y, then the column x.
func WellPosition(well map[string]any) string {
	position := dict(well["position"])
	x, okX := intValue(get(position, "x"))
	y, okY := intValue(get(position, "y"))
	if !okX || !okY || x <= 0 || y <= 0 {
		return "n/a"
	}
	return RowLabel(int(y)) + str(get(position, "x"))
}

func sampleFormula(sample map[string]any) string {
	if truthy(sample["decoupled"]) {
		return ts(sample["sum_formula"])
	}
	return ts(get(dict(sample["molecule"]), "sum_formular"))
}

func wellFilled(well map[string]any) bool {
	if truthy(well["sample"]) {
		return true
	}
	for _, readout := range list(well["readouts"]) {
		if ts(get(dict(readout), "value")) != "" {
			return true
		}
	}
	return false
}

func intOr0(v any) int64 {
	if n, ok := intValue(v); ok {
		return n
	}
	if f, ok := number(v); ok {
		return int64(f)
	}
	return 0
}

// WellplateView is the view model of a wellplate.
func WellplateView(data map[string]any, images map[string]Image, url string) Model {
	notes := []string{}
	size := ""
	width, okW := intValue(data["width"])
	height, okH := intValue(data["height"])
	if size0, ok := intValue(data["size"]); okW && okH && width*height > 0 {
		size = fmt.Sprintf("%d (%sx%s)", width*height, str(data["width"]), str(data["height"])) // WellplateSizeDropdown
	} else if ok && size0 > 0 {
		size = str(data["size"]) // ELN 3.1.x names only the well count
	}
	var titles []string
	for _, title := range list(data["readout_titles"]) {
		titles = append(titles, ts(title))
	}
	wells := dicts(data["wells"])
	var filled []map[string]any
	for _, well := range wells {
		if wellFilled(well) {
			filled = append(filled, well)
		}
	}
	sort.SliceStable(filled, func(i, j int) bool {
		pi, pj := dict(filled[i]["position"]), dict(filled[j]["position"])
		yi, yj := orderKey(get(pi, "y")), orderKey(get(pj, "y"))
		if yi != yj {
			return yi < yj
		}
		return orderKey(get(pi, "x")) < orderKey(get(pj, "x"))
	})

	columns := []string{"Position", "Name", "External label", "Sum formula", "Molarity (M)"}
	withAdditive := false
	for _, well := range filled {
		if ts(well["additive"]) != "" {
			withAdditive = true
		}
	}
	if withAdditive {
		columns = append(columns, "Additive")
	}
	for index, title := range titles {
		if title == "" {
			title = fmt.Sprintf("Readout %d", index+1)
		}
		columns = append(columns, title)
	}
	var rows [][]any
	var targets []Target
	for _, well := range filled {
		sample := dict(well["sample"])
		molarity := ""
		if truthy(get(sample, "molarity_value")) {
			molarity = ts(sample["molarity_value"], 4)
		}
		row := []any{WellPosition(well), ts(get(sample, "short_label")), ts(get(sample, "external_label")),
			sampleFormula(sample), molarity}
		if withAdditive {
			row = append(row, ts(well["additive"]))
		}
		readouts := list(well["readouts"])
		for index := range titles {
			var readout map[string]any
			if index < len(readouts) {
				readout = dict(readouts[index])
			}
			value := ts(get(readout, "value"))
			cell := ""
			if value != "" {
				cell = join2(value, ts(get(readout, "unit")))
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
		if truthy(well["sample"]) {
			targets = append(targets, target("sample", get(sample, "id")))
		} else {
			targets = append(targets, nil)
		}
	}
	rows, targets = capRows(rows, targets, &notes, "filled wells")
	var readoutTitles []string
	for _, title := range titles {
		if title != "" {
			readoutTitles = append(readoutTitles, title)
		}
	}
	sections := []Section{
		Fields("Wellplate", []Row{R("Size", size), R("Readouts", strings.Join(readoutTitles, ", ")),
			R("Labels", userLabels(data))}),
		Text("Description", data["description"]),
	}
	if len(wells) > 0 {
		sections = append(sections, Table(fmt.Sprintf("Wells (%d of %d filled)", len(filled), len(wells)), columns, rows, targets))
	}
	shortLabel := ts(data["short_label"])
	title := ts(data["name"])
	if title == "" {
		title = shortLabel
	}
	return wrap("wellplate", data, url, title, join(shortLabel, size), sections, notes)
}

// orderKey is `w.get("position").get("y") or 0` as a sort key.
func orderKey(v any) float64 {
	if b, ok := v.(bool); ok && b {
		return 1
	}
	if f, ok := numberKindFloat(v); ok {
		return f
	}
	return 0
}

func numberKindFloat(v any) (float64, bool) {
	f, isNum, _ := numberKind(v)
	return f, isNum
}

// join2 is " ".join of the non-empty parts.
func join2(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

// -- screen -------------------------------------------------------------------------

// ScreenView is the view model of a screen.
func ScreenView(data map[string]any, images map[string]Image, url string) Model {
	var plateRows, planRows [][]any
	var plateTargets, planTargets []Target
	for _, w := range dicts(data["wellplates"]) {
		plateRows = append(plateRows, []any{ts(w["name"]), DeltaText(w["description"])})
		plateTargets = append(plateTargets, target("wellplate", w["id"]))
	}
	for _, p := range dicts(data["research_plans"]) {
		planRows = append(planRows, []any{ts(p["name"]), ts(p["short_label"])})
		planTargets = append(planTargets, target("research_plan", p["id"]))
	}
	sections := []Section{
		Fields("Screen", []Row{R("Collaborator", ts(data["collaborator"])), R("Requirements", ts(data["requirements"])),
			R("Conditions", ts(data["conditions"])), R("Result", ts(data["result"])), R("Labels", userLabels(data))}),
		Text("Description", data["description"]),
		Table("Wellplates", []string{"Name", "Description"}, plateRows, plateTargets),
		Table("Research plans", []string{"Name", "Short label"}, planRows, planTargets),
	}
	shortLabel := ts(data["short_label"])
	title := ts(data["name"])
	if title == "" {
		title = shortLabel
	}
	return wrap("screen", data, url, title, shortLabel, sections, nil)
}

// -- cell line ----------------------------------------------------------------------

var biosafety = map[string]string{"S0": "Biosafety level 0", "S1": "Biosafety level 1", "S2": "Biosafety level 2",
	"S3": "Biosafety level 3"}

// CellLineView is the view model of a cell line.
func CellLineView(data map[string]any, images map[string]Image, url string) Model {
	material := dict(data["cellline_material"])
	level := ts(get(material, "biosafety_level"))
	if label, ok := biosafety[level]; ok {
		level = label
	}
	m := func(key string) string { return ts(get(material, key)) }
	sections := []Section{
		Fields("Common properties", []Row{
			R("Cell line name", m("name")), R("Source", m("source")), R("Disease", m("disease")),
			R("Organism", m("organism")), R("Mutation", m("mutation")), R("Variant", m("variant")),
			R("Tissue", m("tissue")), R("Growth medium", m("growth_medium")), R("Biosafety level", level),
			R("Cryopreservation medium", m("cryo_pres_medium")), R("Opt. growth temperature", m("optimal_growth_temp")),
			R("Gender", m("gender")), R("Cell type", m("cell_type")), R("Material description", m("description")),
		}),
		Fields("Sample specific properties", []Row{
			R("Amount", ts(data["amount"]), ts(data["unit"])), R("Passage", ts(data["passage"])),
			R("Name of specific sample", ts(data["name"])), R("Contamination", ts(data["contamination"])),
			R("Sample description", ts(data["description"])),
		}),
	}
	shortLabel := ts(data["short_label"])
	name := ts(data["name"])
	if name == "" {
		name = m("name")
	}
	return wrap("cell_line", data, url, name, join(shortLabel, m("name"), m("source")), sections, nil)
}

// -- device description -------------------------------------------------------------

type column struct{ key, label string }

func rowsTable(title string, items any, columns []column) Section {
	labels := make([]string, len(columns))
	for i, c := range columns {
		labels[i] = c.label
	}
	var rows [][]any
	for _, item := range dicts(items) {
		cells := make([]any, len(columns))
		for i, c := range columns {
			cells[i] = ts(item[c.key])
		}
		rows = append(rows, cells)
	}
	return Table(title, labels, rows, nil)
}

// DeviceDescriptionView is the view model of a device description.
func DeviceDescriptionView(data map[string]any, images map[string]Image, url string) Model {
	f := func(label, key string, unit ...string) Row {
		row := Row{Label: label, Value: ts(data[key])}
		if len(unit) > 0 {
			row.Unit = unit[0]
		}
		return row
	}
	weight := ts(data["weight"])
	weightUnit := ""
	if weight != "" {
		weightUnit = ts(data["weight_unit"])
	}
	helpers := ""
	if truthy(data["helpers_uploaded"]) {
		helpers = "yes"
	}
	maintenance := []column{{"date", "Date"}, {"type", "Type"}, {"details", "Details"}, {"status", "Status"},
		{"costs", "Costs"}, {"time", "Time"}, {"changes", "Changes"}}
	sections := []Section{
		Fields("Device", []Row{f("Name", "name"), f("Device class", "device_class"),
			f("Device class detail", "device_class_detail"), f("Operation mode", "operation_mode"),
			f("Device type name", "device_type_name"), f("Device type ID", "device_type_id"),
			f("Device type ID type", "device_type_id_type"), R("Labels", userLabels(data))}),
		Fields("General description", []Row{
			f("Model name", "vendor_device_name"), f("Model ID", "vendor_device_id"), f("Serial no", "serial_number"),
			f("Manufacturer name", "vendor_company_name"), f("Manufacturer ID", "vendor_id"),
			f("Manufacturer ID type", "vendor_id_type"), f("Description", "description"), f("Tags", "general_tags")}),
		Fields("Version specific information", []Row{
			f("Version", "version_number"), f("Started: Installation date", "version_installation_start_date"),
			f("End date", "version_installation_end_date"), f("Identifier type", "version_identifier_type"),
			f("Identifier (DOI)", "version_doi"), f("Identifier (DOI) link", "version_doi_url"),
			f("Characterization of this version", "version_characterization")}),
		rowsTable("Operators", data["operators"], []column{{"name", "Name"}, {"phone", "Phone"}, {"email", "eMail"},
			{"type", "Type"}, {"comment", "Comment"}}),
		Fields("Owner", []Row{f("Institution", "owner_institution"), f("eMail", "owner_email"), f("ID", "owner_id"),
			f("ID type", "owner_id_type")}),
		Fields("Location", []Row{f("Institution", "university_campus"), f("Institute", "institute"),
			f("Building", "building"), f("Room", "room")}),
		Fields("Inventory", []Row{f("Inventory ID", "inventory_id"),
			f("Alternative identifier / label", "alternative_identifier")}),
		Fields("Access options", []Row{f("Infrastructure assignment", "infrastructure_assignment"),
			f("Access options", "access_options"), f("Comments", "access_comments")}),
		Fields("Software and interfaces", []Row{f("Application name", "application_name"),
			f("Version", "application_version"), f("Vendor URL", "vendor_url")}),
		Fields("Manuals, documentation and helpers", []Row{
			R("Additional helpers uploaded to attachments", helpers), f("Policies and user information", "policies_and_user_information")}),
		Fields("Information for publications", []Row{f("Description for methods part", "description_for_methods_part")}),
		Fields("Physical descriptions", []Row{f("Size", "size"), R("Weight", weight, weightUnit)}),
		Fields("Maintenance", []Row{f("Maintenance contract available", "maintenance_contract_available"),
			f("Scheduling", "maintenance_scheduling")}),
		rowsTable("Contact for maintenance and repair", data["contact_for_maintenance"], []column{
			{"company", "Company"}, {"contact", "Contact"}, {"email", "eMail"}, {"phone", "Phone"}, {"comment", "Comment"}}),
		rowsTable("Planned maintenance", data["planned_maintenance"], maintenance),
		rowsTable("Consumables needed for maintenance", data["consumables_needed_for_maintenance"], []column{
			{"name", "Name"}, {"type", "Type"}, {"number", "Number"}, {"status", "Status"}, {"costs", "Costs"},
			{"details", "Details"}}),
		rowsTable("Unexpected maintenance and repair", data["unexpected_maintenance"], maintenance),
		Fields("Unexpected power shutdown", []Row{
			f("Measures after complete power shutdown", "measures_after_full_shut_down"),
			f("Measures for a running device with short shutdown period", "measures_after_short_shut_down")}),
		Fields("Planned offline period", []Row{
			f("Measures to plan an offline period", "measures_to_plan_offline_period"),
			f("Re-Start after planned offline time", "restart_after_planned_offline_period")}),
	}
	notes := []string{}
	if truthy(data["ontologies"]) && len(list(data["ontologies"])) > 0 {
		notes = append(notes, "The ontologies of the Details tab are not shown yet.")
	}
	shortLabel := ts(data["short_label"])
	title := ts(data["name"])
	if title == "" {
		title = shortLabel
	}
	return wrap("device_description", data, url, title, join(shortLabel, ts(data["device_class"])), sections, notes)
}

// -- sequence based macromolecule sample ---------------------------------------------

var sbmmLabels = map[string]map[string]string{
	"sbmm_type":    {"protein": "Protein"},
	"sbmm_subtype": {"unmodified": "Unmodified", "glycoprotein": "Glycoprotein"},
	"uniprot_derivation": {"uniprot_unknown": "Does not exist",
		"uniprot": "Protein used as described in Uniprot / reference", "uniprot_modified": "Used modified protein"},
	"function_or_application": {"enzyme": "Enzyme", "hormone": "Hormone", "structural": "Structural",
		"component": "Component", "energy_source": "Energy source"},
	"obtained_by":             {"purchased": "Purchased", "self_produced": "Self Produced"},
	"formulation":             {"dissolved": "Dissolved", "solid": "Solid"},
	"heterologous_expression": {"yes": "Yes", "no": "No", "unknown": "Unknown"},
}

var proteinModifications = []column{{"modification_n_terminal", "N-terminal"}, {"modification_c_terminal", "C-terminal"},
	{"modification_insertion", "Insertion"}, {"modification_deletion", "Deletion"},
	{"modification_mutation", "Mutation"}, {"modification_other", "Others"}}

var postTranslational = []struct {
	key, label string
	parts      []column
}{
	{"phosphorylation", "Phosphorylation", []column{{"ser", "Ser"}, {"thr", "Thr"}, {"tyr", "Tyr"}}},
	{"glycosylation", "Glycosylation", []column{{"n_linked_asn", "N-linked Asn"}, {"o_linked_lys", "O-linked Lys"},
		{"o_linked_ser", "O-linked Ser"}, {"o_linked_thr", "O-linked Thr"}}},
	{"acetylation", "Acetylation", nil},
	{"hydroxylation", "Hydroxylation", []column{{"lys", "Lys"}, {"pro", "Pro"}}},
	{"methylation", "Methylation", []column{{"arg", "Arg"}, {"glu", "Glu"}, {"lys", "Lys"}}},
}

// sbmmAmounts are (label, value key) of PropertiesForm.js "Sample Characteristics".
var sbmmAmounts = []column{{"concentration", "Concentration"}, {"molarity", "Molarity"},
	{"concentration_rt", "Concentration (room temp.)"}, {"activity_per_volume", "Activity in U/L"},
	{"activity_per_mass", "Activity in U/g"}, {"volume_as_used", "Volume as used"},
	{"amount_as_used_mol", "Amount as used (mol)"}, {"amount_as_used_mass", "Amount as used (mass)"},
	{"activity", "Activity"}}

func choice(key string, value any) string {
	text := ts(value)
	if label, ok := sbmmLabels[key][text]; ok {
		return label
	}
	return text
}

func modifications(sbmm map[string]any) []Row {
	var rows []Row
	sequence := dict(sbmm["protein_sequence_modifications"])
	for _, mod := range proteinModifications {
		if truthy(sequence[mod.key]) {
			rows = append(rows, R(mod.label, orText(ts(sequence[mod.key+"_details"]), "yes")))
		}
	}
	post := dict(sbmm["post_translational_modifications"])
	for _, entry := range postTranslational {
		if !truthy(post[entry.key+"_enabled"]) {
			continue
		}
		var details []string
		for _, part := range entry.parts {
			if truthy(post[entry.key+"_"+part.key+"_enabled"]) {
				details = append(details, part.label+": "+orText(ts(post[entry.key+"_"+part.key+"_details"]), "yes"))
			}
		}
		if entry.key == "acetylation" && post["acetylation_lysin_number"] != nil {
			details = append(details, "Lysin No: "+ts(post["acetylation_lysin_number"]))
		}
		rows = append(rows, R(entry.label, orText(strings.Join(details, "; "), "yes")))
	}
	if truthy(post["other_modifications_enabled"]) {
		rows = append(rows, R("Other modifications", orText(ts(post["other_modifications_details"]), "yes")))
	}
	return rows
}

func orText(text, fallback string) string {
	if text == "" {
		return fallback
	}
	return text
}

// SBMMSampleView is the view model of a sequence based macromolecule sample.
func SBMMSampleView(data map[string]any, images map[string]Image, url string) Model {
	sbmm := dict(data["sequence_based_macromolecule"])
	both := func(key string) any { // the sample's own value first (the ELN keeps it in either place)
		value := data[key]
		if value != nil && !eqStr(value, "") {
			return value
		}
		return sbmm[key]
	}
	sequence := ts(sbmm["sequence"])
	var sequenceSection Section
	if sequence != "" {
		sequenceSection = Section{"title": "Sequence", "kind": "text", "text": sequence}
	}
	characteristics := []Row{
		R("Name", ts(data["name"])), R("Short label", ts(data["short_label"])),
		R("External label", ts(data["external_label"])),
		R("Function or application", choice("function_or_application", data["function_or_application"])),
		R("Obtained by", choice("obtained_by", data["obtained_by"])), R("Supplier", ts(data["supplier"])),
	}
	for _, amount := range sbmmAmounts {
		value := ts(data[amount.key+"_value"])
		unit := ""
		if value != "" {
			unit = ts(data[amount.key+"_unit"])
		}
		characteristics = append(characteristics, R(amount.label, value, unit))
	}
	characteristics = append(characteristics,
		R("Formulation", choice("formulation", data["formulation"])),
		R("Purity", ts(data["purity"])), R("Purity detection", ts(data["purity_detection"])),
		R("Purification method", ts(data["purification_method"])), R("Labels", userLabels(data)))
	sections := []Section{
		Fields("Protein", []Row{
			R("Type", choice("sbmm_type", sbmm["sbmm_type"])),
			R("Subtype of protein", choice("sbmm_subtype", sbmm["sbmm_subtype"])),
			R("Derivation", choice("uniprot_derivation", sbmm["uniprot_derivation"])),
			R("UniProt number", ts(sbmm["primary_accession"])),
			R("Own ID", ts(sbmm["own_identifier"])), R("Other reference ID", ts(sbmm["other_identifier"])),
			R("Short name", ts(sbmm["short_name"])), R("Full name", ts(sbmm["full_name"])),
			R("EC number", ts(sbmm["ec_numbers"])),
			R("Sequence length", ts(sbmm["sequence_length"])),
			R("Sequence mass", ts(sbmm["molecular_weight"]), "kD"),
			R("Pdb DOI", ts(sbmm["pdb_doi"])), R("Link pdb", ts(sbmm["link_pdb"])),
			R("Link UniProt", ts(sbmm["link_uniprot"])),
			R("Heterologous expression", choice("heterologous_expression", both("heterologous_expression"))),
			R("Organism", ts(both("organism"))), R("Taxon ID", ts(both("taxon_id"))),
			R("Strain", ts(both("strain"))), R("Tissue", ts(both("tissue"))),
			R("Localisation", ts(both("localisation")))}),
		Fields("Modifications", modifications(sbmm)),
		sequenceSection,
		Fields("Sample characteristics", characteristics),
	}
	shortLabel := ts(data["short_label"])
	name := ts(data["name"])
	if name == "" {
		name = ts(sbmm["short_name"])
	}
	if name == "" {
		name = shortLabel
	}
	other := ""
	if ts(sbmm["short_name"]) != name {
		other = ts(sbmm["short_name"])
	}
	return wrap("sequence_based_macromolecule_sample", data, url, name, join(shortLabel, other), sections, nil)
}
