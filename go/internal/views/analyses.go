package views

import (
	"regexp"
	"strconv"
	"strings"
)

// children are the children of a container JSON of one `container_type`, deleted ones left out.
func children(container any, kind string) []map[string]any {
	var found []map[string]any
	for _, child := range list(get(dict(container), "children")) {
		if m := dict(child); m != nil && eqStr(m["container_type"], kind) && !truthy(m["is_deleted"]) {
			found = append(found, m)
		}
	}
	return found
}

// analysisContainers are the analysis containers of an element JSON: root ->
// "analyses" -> "analysis" (the web client's order, the order stored).
func analysisContainers(data map[string]any) []map[string]any {
	var found []map[string]any
	for _, group := range children(data["container"], "analyses") {
		found = append(found, children(group, "analysis")...)
	}
	return found
}

func attachments(dataset map[string]any) []map[string]any {
	var found []map[string]any
	for _, item := range list(dataset["attachments"]) {
		att := dict(item)
		if att == nil || truthy(att["is_deleted"]) || truthy(att["is_new"]) {
			continue
		}
		if id := att["id"]; id == nil || eqStr(id, "") {
			continue
		}
		found = append(found, att)
	}
	return found
}

var updatedPattern = regexp.MustCompile(`^\s*(\d+)\.(\d+)\.(\d+),?\s+(\d+):(\d+):(\d+)`)

// updatedKey is the sort key of an attachment's "updated_at" ("17.11.2026,
// 20:33:07 +0000", imageHelper.js' DD.MM.YYYY, HH:mm:ss Z); text that does not
// parse sorts first.
func updatedKey(att map[string]any) [6]int {
	var key [6]int
	found := updatedPattern.FindStringSubmatch(strOr(att["updated_at"]))
	if found == nil {
		return key
	}
	day, _ := strconv.Atoi(found[1])
	month, _ := strconv.Atoi(found[2])
	year, _ := strconv.Atoi(found[3])
	hour, _ := strconv.Atoi(found[4])
	minute, _ := strconv.Atoi(found[5])
	second, _ := strconv.Atoi(found[6])
	return [6]int{year, month, day, hour, minute, second}
}

func keyLess(a, b [6]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// canPreview is imageHelper.js isPreviewableAttachment: only `previewable: false` excludes a file.
func canPreview(att map[string]any) bool {
	b, ok := att["previewable"].(bool)
	return !(ok && !b)
}

func attachmentID(att map[string]any) (int64, bool) {
	switch x := att["id"].(type) {
	case string:
		n, err := strconv.ParseInt(pyStrip(x), 10, 64)
		return n, err == nil
	}
	if f, isNum, _ := numberKind(att["id"]); isNum {
		return int64(f), true
	}
	return 0, false
}

// AnalysisPreviewAttachment is the id of the attachment whose thumbnail is the
// analysis' preview, as the web client picks it (imageHelper.js
// getAttachmentFromContainer / getContainerImageData): the preferred thumbnail
// when it is still a previewable attachment of the analysis, else among the
// attachments with a thumbnail (previewable ones first) the one named
// "combined", else the latest; false without.
func AnalysisPreviewAttachment(analysis map[string]any) (int64, bool) {
	var atts []map[string]any
	for _, dataset := range children(analysis, "dataset") {
		atts = append(atts, attachments(dataset)...)
	}
	preferred := get(dict(analysis["extended_metadata"]), "preferred_thumbnail")
	if preferred != nil && !eqStr(preferred, "") {
		for _, att := range atts {
			if canPreview(att) && str(att["id"]) == pyStrip(str(preferred)) {
				if id, ok := attachmentID(att); ok {
					return id, true
				}
			}
		}
	}
	var thumbed, previewable []map[string]any
	for _, att := range atts {
		if truthy(att["thumb"]) {
			thumbed = append(thumbed, att)
			if canPreview(att) {
				previewable = append(previewable, att)
			}
		}
	}
	candidates := previewable
	if len(candidates) == 0 {
		candidates = thumbed
	}
	var combined []map[string]any
	for _, att := range candidates {
		if strings.Contains(strings.ToLower(strOr(att["filename"])), "combined") {
			combined = append(combined, att)
		}
	}
	pool := combined
	if len(pool) == 0 {
		pool = candidates
	}
	if len(pool) == 0 {
		return 0, false
	}
	best := pool[0]
	for _, att := range pool[1:] {
		if keyLess(updatedKey(best), updatedKey(att)) {
			best = att
		}
	}
	return attachmentID(best)
}

// kindLabel: "CHMO:0000593 | 1H NMR" -> "1H NMR" (the part after the bar, as the web client shows it).
func kindLabel(kind any) string {
	text := pyStrip(strOr(kind))
	if _, after, found := strings.Cut(text, "|"); found {
		return pyStrip(after)
	}
	return text
}

// datasetRows are the metadata of a dataset (LabIMotion's `dataset.properties`,
// layers as for a generic element) as flat rows: the dataset type, then every
// filled field ("Layer · Field" when there are several layers).
func datasetRows(dataset map[string]any) []map[string]any {
	rows := []map[string]any{}
	meta := dict(dataset["dataset"])
	if meta == nil {
		return rows
	}
	if truthy(meta["klass_label"]) {
		rows = append(rows, map[string]any{"label": "Type", "value": str(meta["klass_label"]), "unit": ""})
	}
	if properties := dict(meta["properties"]); properties != nil && isDict(properties["layers"]) {
		options := MergedSelectOptions(properties, meta["properties_release"])
		var sections []Section
		for _, section := range PropertiesSections(properties, options, "") {
			if eqStr(section["kind"], "fields") {
				sections = append(sections, section)
			}
		}
		for _, section := range sections {
			for _, row := range section["rows"].([]map[string]any) {
				label := str(row["label"])
				if len(sections) != 1 {
					label = str(section["title"]) + " · " + label
				}
				rows = append(rows, map[string]any{"label": label, "value": row["value"], "unit": row["unit"]})
			}
		}
	}
	return rows
}

// AnalysesSection is the "analyses" section of an element JSON (nil without analyses):
//
//	{"title": "Analyses", "kind": "analyses", "analyses": [
//	   {"id", "name", "kind", "status", "text", "markup", "preview": bool, "preview_attachment": id | nil,
//	    "datasets": [{"id", "name", "instrument", "rows": [{"label", "value", "unit"}],
//	                  "files": [{"id", "name", "size", "mime", "thumb": bool}]}]}]}
//
// Deleted analyses, datasets and files are left out. `thumb` = the file has a
// thumbnail or the server says it is previewable as an image.
func AnalysesSection(data map[string]any) Section {
	if data == nil {
		return nil
	}
	analyses := []map[string]any{}
	for _, analysis := range analysisContainers(data) {
		meta := dict(analysis["extended_metadata"])
		texts := []string{DeltaText(analysis["description"]), DeltaText(get(meta, "content"))}
		markups := []string{DeltaMarkup(analysis["description"]), DeltaMarkup(get(meta, "content"))}
		datasets := []map[string]any{}
		for _, dataset := range children(analysis, "dataset") {
			dmeta := dict(dataset["extended_metadata"])
			files := []map[string]any{}
			for _, att := range attachments(dataset) {
				mime := strOr(att["content_type"])
				var size any
				if n, ok := intValue(att["filesize"]); ok && !isBool(att["filesize"]) {
					size = n
				}
				thumb := truthy(att["thumb"])
				if b, ok := att["previewable"].(bool); ok && b && strings.HasPrefix(mime, "image/") {
					thumb = true
				}
				files = append(files, map[string]any{"id": plain(att["id"]), "name": strOr(att["filename"]), "size": size,
					"mime": mime, "thumb": thumb})
			}
			item := map[string]any{"id": plain(dataset["id"]), "name": strOr(dataset["name"]),
				"instrument": pyStrip(strOr(get(dmeta, "instrument"))), "rows": datasetRows(dataset), "files": files}
			if item["name"] != "" || item["instrument"] != "" || len(item["rows"].([]map[string]any)) > 0 || len(files) > 0 {
				datasets = append(datasets, item)
			}
		}
		var preview any
		id, has := AnalysisPreviewAttachment(analysis)
		if has {
			preview = id
		}
		name := pyStrip(strOr(analysis["name"]))
		if name == "" {
			name = "Analysis"
		}
		analyses = append(analyses, map[string]any{"id": plain(analysis["id"]), "name": name,
			"kind": kindLabel(get(meta, "kind")), "status": pyStrip(strOr(get(meta, "status"))),
			"text": joinNonEmpty(texts, "\n\n"), "markup": joinNonEmpty(markups, "\n\n"),
			"preview": has, "preview_attachment": preview, "datasets": datasets})
	}
	if len(analyses) == 0 {
		return nil
	}
	return Section{"title": "Analyses", "kind": "analyses", "analyses": analyses}
}

func isBool(v any) bool { _, ok := v.(bool); return ok }

func joinNonEmpty(parts []string, sep string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, sep)
}
