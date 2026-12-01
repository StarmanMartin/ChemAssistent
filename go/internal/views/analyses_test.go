package views

import (
	"fmt"
	"strings"
	"testing"
)

// Port of the non-live parts of tests/test_element_analyses.py (the section; preview/download
// through the connection, the proxy and the real helper belong to eln, round 2).

func containerOf(analyses ...any) map[string]any {
	return obj("container", obj("id", 1.0, "container_type", "root", "children", arr(
		obj("id", 2.0, "container_type", "analyses", "children", arr(analyses...)))))
}

func analysisOf(children []any, meta map[string]any) map[string]any {
	return obj("id", 3.0, "name", "A", "container_type", "analysis", "description", "", "extended_metadata", meta,
		"children", arr(children...))
}

func datasetOf(attachments []any, more ...any) map[string]any {
	d := obj("id", 4.0, "name", "D", "container_type", "dataset", "extended_metadata", obj(), "attachments", arr(attachments...))
	for i := 0; i+1 < len(more); i += 2 {
		if _, has := d[more[i].(string)]; !has {
			d[OrderKey] = append(d[OrderKey].([]string), more[i].(string))
		}
		d[more[i].(string)] = more[i+1]
	}
	return d
}

func attachmentOf(id float64, name string, more ...any) map[string]any {
	a := obj("id", id, "filename", name, "content_type", "text/plain", "filesize", 10.0, "thumb", false,
		"updated_at", "01.01.2024, 10:00:00 +0000")
	for i := 0; i+1 < len(more); i += 2 {
		if _, has := a[more[i].(string)]; !has {
			a[OrderKey] = append(a[OrderKey].([]string), more[i].(string))
		}
		a[more[i].(string)] = more[i+1]
	}
	return a
}

func analysesOf(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	section := AnalysesSection(data)
	if section == nil {
		t.Fatal("no analyses section")
	}
	return section["analyses"].([]map[string]any)
}

func TestRecordedV401Container(t *testing.T) {
	section := AnalysesSection(load(t, "analyses_sample_v401.json"))
	eq(t, section["title"], any("Analyses"))
	eq(t, section["kind"], any("analyses"))
	list := section["analyses"].([]map[string]any)
	eq(t, len(list), 1)
	ana := list[0]
	eq(t, ana["name"], any("NMR 1"))
	eq(t, ana["kind"], any("1H NMR"))
	eq(t, ana["status"], any("Confirmed"))
	eq(t, ana["text"], any("Looks fine"))
	eq(t, ana["preview"], any(false))
	eq(t, ana["preview_attachment"], nil)
	datasets := ana["datasets"].([]map[string]any)
	eq(t, len(datasets), 2)
	csv, picture := datasets[0], datasets[1]
	eq(t, csv["name"], any("data.csv"))
	eq(t, csv["instrument"], any(""))
	eq(t, len(csv["rows"].([]map[string]any)), 0)
	jsonEq(t, csv["files"], `[{"id": 34, "name": "data.csv", "size": 12, "mime": "text/csv", "thumb": false}]`)
	// no thumbnail yet, but the server says it can show an image
	jsonEq(t, picture["files"], `[{"id": 35, "name": "pic.png", "size": 73, "mime": "image/png", "thumb": true}]`)
}

func TestViewAppendsTheSectionToEveryElement(t *testing.T) {
	data := load(t, "analyses_sample_v401.json")
	sample := with(load(t, "sample_v401.json"), "container", data["container"])
	model := View("sample", sample, nil, "")
	secs := sectionsOfModel(model)
	eq(t, secs[len(secs)-1]["kind"], any("analyses"))
	for _, s := range secs[:len(secs)-1] {
		if s["kind"] == "analyses" {
			t.Fatal("only last")
		}
	}
	// a generic element (layers) and an element type with an adapter get it too
	generic := with(load(t, "generic_try_v401.json"), "container", data["container"])
	secs = sectionsOfModel(View(str(generic["type"]), generic, nil, ""))
	eq(t, secs[len(secs)-1]["kind"], any("analyses"))
	research := with(load(t, "research_plan_v401.json"), "container", data["container"])
	secs = sectionsOfModel(View("research_plan", research, nil, ""))
	eq(t, secs[len(secs)-1]["kind"], any("analyses"))
}

func TestNoAnalysesNoSection(t *testing.T) {
	for _, data := range []map[string]any{obj(), obj("container", nil), load(t, "sample_v401.json"), containerOf()} {
		if AnalysesSection(data) != nil {
			t.Fatal("section without analyses")
		}
	}
	if contains(kinds(View("sample", load(t, "sample_v401.json"), nil, "")), "analyses") {
		t.Fatal("no analyses in the sample view")
	}
}

func TestAnalysesV312Shape(t *testing.T) {
	ana := analysesOf(t, load(t, "analyses_sample_v312.json"))[0]
	eq(t, ana["kind"], any("13C NMR"))
	eq(t, ana["status"], any("Confirmed"))
	// the description and the content (JSON text of a Quill delta) are both shown
	eq(t, ana["text"], any("<plain>\n\nPeak A"))
	if !strings.Contains(ana["markup"].(string), "<b>A</b>") || !strings.Contains(ana["markup"].(string), "&lt;plain&gt;") {
		t.Fatal(ana["markup"])
	}
	raw := ana["datasets"].([]map[string]any)[0]
	eq(t, raw["instrument"], any("Bruker 400"))
	eq(t, len(raw["rows"].([]map[string]any)), 0)
	files := raw["files"].([]map[string]any)
	eq(t, files[0]["thumb"], any(false))
	eq(t, files[1]["thumb"], any(true))
	jsonEq(t, files[0], `{"id": 11, "name": "fid.zip", "size": 2048, "mime": "application/zip", "thumb": false}`)
	eq(t, ana["preview"], any(true))
	eq(t, ana["preview_attachment"], any(int64(12)))
}

func TestAnalysesOrderDeletedAndDefaults(t *testing.T) {
	deleted := analysisOf(nil, obj("name", "gone"))
	deleted["is_deleted"] = true
	second := with(analysisOf(nil, obj("kind", "free text")), "id", 5.0, "name", "  ")
	first := with(analysisOf([]any{
		datasetOf([]any{attachmentOf(1, "x.txt", "is_deleted", true), attachmentOf(2, "b.txt"), obj("filename", "no id")}),
		with(datasetOf(nil), "id", 9.0, "name", "", "is_deleted", true),
		with(datasetOf(nil), "id", 10.0, "name", ""),
	}, obj("status", nil, "content", parse(t, `{"ops": [{"insert": "\n"}]}`))), "id", 6.0, "name", "First")
	list := analysesOf(t, containerOf(first, deleted, second))
	eq(t, len(list), 2)
	eq(t, list[0]["name"], any("First"))
	eq(t, list[1]["name"], any("Analysis"))
	one, two := list[0], list[1]
	eq(t, one["text"], any(""))
	eq(t, one["status"], any(""))
	eq(t, one["kind"], any(""))
	datasets := one["datasets"].([]map[string]any)
	eq(t, len(datasets), 1) // the empty dataset 10 and the deleted one are left out
	eq(t, str(datasets[0]["id"]), "4")
	files := datasets[0]["files"].([]map[string]any)
	eq(t, len(files), 1)
	eq(t, str(files[0]["id"]), "2")
	eq(t, two["kind"], any("free text"))
}

func TestAnalysesFileSizeUnknownAndMime(t *testing.T) {
	data := containerOf(analysisOf([]any{datasetOf([]any{
		attachmentOf(1, "x.txt", "filesize", nil, "content_type", nil), attachmentOf(2, "x.txt", "filesize", "12")})}, obj()))
	files := analysesOf(t, data)[0]["datasets"].([]map[string]any)[0]["files"].([]map[string]any)
	if files[0]["size"] != nil || files[0]["mime"] != "" || files[1]["size"] != nil {
		t.Fatal(files)
	}
}

func TestAnalysesDatasetMetadataRows(t *testing.T) {
	layers := parse(t, `{"general": {"key": "general", "label": "General", "position": 1, "fields": [
		{"field": "frequency", "label": "Frequency", "type": "system-defined", "position": 1, "value": "400",
		 "option_layers": "frequency", "value_system": "MHz"},
		{"field": "solvent", "label": "Solvent", "type": "text", "position": 2, "value": "CDCl3"},
		{"field": "empty", "label": "Empty", "type": "text", "position": 3, "value": ""}]}}`)
	meta := obj("klass_label", "NMR", "properties", obj("layers", layers))
	datasetRowsOf := func(meta any) []map[string]any {
		return analysesOf(t, containerOf(analysisOf([]any{datasetOf(nil, "dataset", meta)}, obj())))[0]["datasets"].([]map[string]any)[0]["rows"].([]map[string]any)
	}
	rows := datasetRowsOf(meta)
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s=%s", r["label"], r["value"]))
	}
	equalStrings(t, got, []string{"Type=NMR", "Frequency=400", "Solvent=CDCl3"})
	eq(t, rows[1]["unit"], any("MHz"))
	// several layers: the layer title is part of the label
	layers["second"] = parse(t, `{"key": "second", "label": "More", "position": 2,
		"fields": [{"field": "a", "label": "A", "type": "text", "position": 1, "value": "x"}]}`)
	layers[OrderKey] = append(layers[OrderKey].([]string), "second")
	rows = datasetRowsOf(meta)
	eq(t, rows[len(rows)-2]["label"], any("General · Solvent"))
	eq(t, rows[len(rows)-1]["label"], any("More · A"))
	// broken metadata is ignored
	for _, broken := range []any{nil, "x", parse(t, `{"properties": null}`), parse(t, `{"properties": {"layers": []}}`), parse(t, `{"klass_label": null}`)} {
		AnalysesSection(containerOf(analysisOf([]any{datasetOf(nil, "dataset", broken)}, obj())))
	}
}

func TestPreviewAttachmentChoice(t *testing.T) {
	pick := func(atts []any, meta ...any) any {
		m := obj()
		for i := 0; i+1 < len(meta); i += 2 {
			m[meta[i].(string)] = meta[i+1]
		}
		if id, ok := AnalysisPreviewAttachment(analysisOf([]any{datasetOf(atts)}, m)); ok {
			return id
		}
		return nil
	}
	old := attachmentOf(1, "a.png", "thumb", true, "updated_at", "01.01.2024, 10:00:00 +0000")
	newer := attachmentOf(2, "b.png", "thumb", true, "updated_at", "02.01.2024, 09:00:00 +0000")
	combined := attachmentOf(3, "My_Combined.png", "thumb", true, "updated_at", "01.01.2020, 10:00:00 +0000")
	i64 := func(n int64) any { return n }
	eq(t, pick([]any{old, newer}), i64(2))
	eq(t, pick([]any{newer, old}), i64(2))                             // the latest
	eq(t, pick([]any{old, newer, combined}), i64(3))                   // "combined" wins
	eq(t, pick([]any{attachmentOf(4, "x.txt", "thumb", false)}), nil)  // no thumbnail
	eq(t, pick([]any{old, newer}, "preferred_thumbnail", "1"), i64(1)) // the preferred one
	eq(t, pick([]any{old, newer}, "preferred_thumbnail", " 1 "), i64(1))
	eq(t, pick([]any{old, newer}, "preferred_thumbnail", "99"), i64(2))                            // gone: back to the default
	eq(t, pick([]any{with(old, "previewable", false), with(newer, "previewable", false)}), i64(2)) // only when nothing else
	eq(t, pick([]any{with(newer, "previewable", false), old}), i64(1))                             // previewable ones first
	eq(t, pick([]any{with(old, "is_deleted", true)}), nil)
	eq(t, pick([]any{with(old, "thumb", true, "updated_at", "garbage"), newer}), i64(2))
}

func TestPreviewLimitsAreTheDesignOnes(t *testing.T) {
	eq(t, MaxPreviewBytes, 5_000_000)
	eq(t, MaxDownloadBytes, 50_000_000)
}
