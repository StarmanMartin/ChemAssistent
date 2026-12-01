package eln

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

const fixtureDir = "../../testdata/compat/views/fixtures"

func fixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// serveRecord serves a fixture as the answer of a detail route: {"<key>": record, "attachments": []}.
func (f *fakeELN) serveRecord(route, key string, id int, record []byte) {
	f.rawDetails[fmt.Sprintf("%s/%d", route, id)] = []byte(fmt.Sprintf(`{%q:%s,"attachments":[]}`, key, record))
}

func canonical(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func parsed(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	data, err := views.ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// -- the join gives what views.View gives for the same JSON and images ----------

func TestDetailsOfASampleWithItsStructure(t *testing.T) {
	for _, line := range []struct{ version, fixture string }{{"4.0.2", "sample_v401.json"}, {"3.1.2", "sample_v312.json"}} {
		t.Run(line.version, func(t *testing.T) {
			f := newFake(t, line.version)
			record := fixtureBytes(t, line.fixture)
			f.serveRecord("samples", "sample", 7, record)
			data := parsed(t, record)
			refs := views.ImageRefs("sample", data)
			if len(refs) != 1 {
				t.Fatalf("the fixture has no structure image: %v", refs)
			}
			svg := `<svg xmlns="http://www.w3.org/2000/svg"><circle r="1"/></svg>`
			for _, path := range refs {
				f.files[path] = fakeFile{ctype: "image/svg+xml", body: []byte(svg)}
			}
			got, err := f.source(nil).Details(bg, "sample", 7, "10")
			if err != nil {
				t.Fatal(err)
			}
			want := views.View("sample", data, map[string]views.Image{"image": {Mime: "image/svg+xml", Data: svg}}, f.URL+"/mydb/collection/10/sample/7")
			if canonical(t, got) != canonical(t, want) {
				t.Fatalf("differs\n got %.300s\nwant %.300s", canonical(t, got), canonical(t, want))
			}
			if got["image"] == nil || got["url"] != f.URL+"/mydb/collection/10/sample/7" {
				t.Fatalf("image %v url %v", got["image"], got["url"])
			}
		})
	}
}

func TestDetailsKeepsTheServersKeyOrder(t *testing.T) {
	// The elemental composition rows follow the JSON's key order (a Go map would sort them).
	f := newFake(t, "4.0.2")
	record := fixtureBytes(t, "sample_v401.json")
	f.serveRecord("samples", "sample", 7, record)
	got, err := f.source(nil).Details(bg, "sample", 7, "")
	if err != nil {
		t.Fatal(err)
	}
	want := views.View("sample", parsed(t, record), nil, "")
	// the image is missing on the fake (404): a note, otherwise the same
	got["notes"], want["notes"] = nil, nil
	if canonical(t, got) != canonical(t, want) {
		t.Fatal("the model differs from the one made of the ordered JSON")
	}
	if got["url"] != "" {
		t.Fatalf("no collection, no url: %v", got["url"])
	}
}

func TestDetailsOfReactionsAndOtherBuiltinTypes(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.classes = append(f.classes,
		map[string]any{"name": "research_plan", "label": "Research plan", "is_active": true},
		map[string]any{"name": "wellplate", "label": "Wellplate", "is_active": true},
		map[string]any{"name": "screen", "label": "Screen", "is_active": true},
		map[string]any{"name": "cell_line", "label": "Cell line", "is_active": true},
		map[string]any{"name": "device_description", "label": "Device", "is_active": true},
		map[string]any{"name": "sequence_based_macromolecule_sample", "label": "SBMM", "is_active": true})
	cases := []struct{ typ, route, key, fixture string }{
		{"reaction", "reactions", "reaction", "reaction_v401.json"},
		{"research_plan", "research_plans", "research_plan", "research_plan_v401.json"},
		{"wellplate", "wellplates", "wellplate", "wellplate_v401.json"},
		{"screen", "screens", "screen", "screen_v401.json"},
		{"cell_line", "cell_lines", "", "cell_line_v401.json"},
		{"device_description", "device_descriptions", "device_description", "device_description_v401.json"},
		{"sequence_based_macromolecule_sample", "sequence_based_macromolecule_samples", "sequence_based_macromolecule_sample", "sbmm_v401.json"},
	}
	s := f.source(nil)
	for i, c := range cases {
		record := fixtureBytes(t, c.fixture)
		if c.key == "" { // a cell line's answer is the record itself
			f.rawDetails[fmt.Sprintf("%s/%d", c.route, i+1)] = record
		} else {
			f.serveRecord(c.route, c.key, i+1, record)
		}
		got, err := s.Details(bg, c.typ, int64(i+1), "3")
		if err != nil {
			t.Fatalf("%s: %v", c.typ, err)
		}
		if got["unsupported"] != nil || got["type"] != c.typ {
			t.Fatalf("%s: %v", c.typ, got)
		}
		// Every image is a 404 on the fake: the same as View with no images, plus the notes.
		want := views.View(c.typ, parsed(t, record), nil, f.URL+fmt.Sprintf("/mydb/collection/3/%s/%d", c.typ, i+1))
		extra := len(notesOf(got)) - len(notesOf(want))
		if extra < 0 {
			t.Fatalf("%s: notes got lost", c.typ)
		}
		got["notes"], want["notes"] = nil, nil
		if canonical(t, got) != canonical(t, want) {
			t.Fatalf("%s differs\n got %.300s\nwant %.300s", c.typ, canonical(t, got), canonical(t, want))
		}
	}
}

// -- notes, errors, stubs --------------------------------------------------------

func TestDetailsAppendsImageNotesToTheModelsNotes(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.serveRecord("samples", "sample", 7, []byte(`{"id":7,"short_label":"S-7","name":"x","molecule":{"molecule_svg_file":"gone.svg"}}`))
	got, err := f.source(nil).Details(bg, "sample", 7, "")
	if err != nil {
		t.Fatal(err)
	}
	if got["image"] != nil || strings.Join(notesOf(got), "|") != "The structure image could not be loaded." {
		t.Fatalf("%v %v", got["image"], got["notes"])
	}
	// too large: the helper's note says so, the view adds nothing of its own
	f.files["/images/molecules/big.svg"] = fakeFile{ctype: "image/svg+xml", body: []byte(strings.Repeat("a", MaxImageBytes+1))}
	f.serveRecord("samples", "sample", 8, []byte(`{"id":8,"molecule":{"molecule_svg_file":"big.svg"}}`))
	got, err = f.source(nil).Details(bg, "sample", 8, "")
	if err != nil || got["image"] != nil || strings.Join(notesOf(got), "|") != ImageTooLargeText("structure") {
		t.Fatalf("%v %v %v", err, got["image"], got["notes"])
	}
}

func TestDetailsStubsForTypesWithoutAView(t *testing.T) {
	f := newFake(t, "3.1.2")
	f.classes = append(f.classes, map[string]any{"name": "cell_line", "label": "Cell line"}, map[string]any{"name": "vessel", "label": "Vessel"})
	s := f.source(nil)
	for _, typ := range []string{"cell_line", "vessel", "generic_element", "nothing"} {
		got, err := s.Details(bg, typ, 4, "1")
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if canonical(t, got) != fmt.Sprintf(`{"id":4,"type":%q,"unsupported":true}`, typ) {
			t.Fatalf("%s: %s", typ, canonical(t, got))
		}
	}
}

func TestDetailsErrorsAreReadable(t *testing.T) {
	f := newFake(t, "4.0.2")
	_, err := f.source(nil).Details(bg, "sample", 99, "1")
	wantError(t, err, "404")
	wantError(t, err, "loading sample 99")
	s := f.source(func(c *config.Config) { c.Password = "wrong" })
	_, err = s.Details(bg, "sample", 1, "")
	wantError(t, err, LoginFailed)
}

func TestDetailsOfAnExpiredSessionLoginsInAgainForTheWholePair(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.serveRecord("samples", "sample", 7, []byte(`{"id":7,"name":"x","molecule":{"molecule_svg_file":"m.svg"}}`))
	f.files["/images/molecules/m.svg"] = fakeFile{ctype: "image/svg+xml", body: []byte("<svg/>")}
	f.failOnce["/images/molecules/m.svg"] = true // the session ends between the JSON and the image
	got, err := f.source(nil).Details(bg, "sample", 7, "1")
	if err != nil || got["image"] == nil || len(notesOf(got)) != 0 {
		t.Fatalf("%v %v %v", err, got["image"], got["notes"])
	}
	if f.posts != 2 || f.count("GET /api/v1/samples/7.json") != 2 {
		t.Fatalf("logins %d, element reads %d", f.posts, f.count("GET /api/v1/samples/7.json"))
	}
}

func TestDetailsCancelledByTheCaller(t *testing.T) {
	f := newFake(t, "4.0.2")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := f.source(nil).Details(ctx, "sample", 7, ""); err == nil || err != ctx.Err() {
		t.Fatalf("%v", err)
	}
}

// -- generic elements --------------------------------------------------------------

func TestDetailsOfAGenericElement(t *testing.T) {
	f := newFake(t, "4.0.2")
	record := fixtureBytes(t, "generic_wrk_v401.json")
	f.serveRecord("generic_elements", "element", 6, record)
	got, err := f.source(nil).Details(bg, "wrk", 6, "2")
	if err != nil {
		t.Fatal(err)
	}
	want := views.View("wrk", parsed(t, record), nil, f.URL+"/mydb/collection/2/wrk/6")
	if got["unsupported"] != nil || canonical(t, got) != canonical(t, want) {
		t.Fatalf("differs\n got %.300s\nwant %.300s", canonical(t, got), canonical(t, want))
	}
	for _, r := range f.log() {
		if strings.Contains(r, "/images/") {
			t.Fatalf("a generic element loads no images: %s", r)
		}
	}
	// Without its own class the server's goes in as element_klass.
	var bare map[string]any
	_ = json.Unmarshal(record, &bare)
	delete(bare, "element_klass")
	raw, _ := json.Marshal(bare)
	f.serveRecord("generic_elements", "element", 7, raw)
	got, err = f.source(nil).Details(bg, "wrk", 7, "")
	if err != nil || got["unsupported"] != nil {
		t.Fatalf("%v %v", err, got)
	}
	wantBare := views.View("wrk", withKlass(t, raw, f.classes[2]), nil, "")
	if canonical(t, got) != canonical(t, wantBare) {
		t.Fatalf("with the server's class\n got %.300s\nwant %.300s", canonical(t, got), canonical(t, wantBare))
	}
}

func withKlass(t *testing.T, raw []byte, class map[string]any) map[string]any {
	data := parsed(t, raw)
	klass := map[string]any{}
	for k, v := range class {
		if k != "properties_template" {
			klass[k] = v
		}
	}
	data["element_klass"] = klass
	return data
}

// -- analyses and their previews -------------------------------------------------

func TestDetailsRemembersTheAnalysisPreviews(t *testing.T) {
	f := newFake(t, "4.0.2")
	// the recorded analysis has a picture the server made no thumbnail of: give it one
	record := []byte(regexp.MustCompile(`"thumb": false`).ReplaceAllString(string(fixtureBytes(t, "analyses_sample_v401.json")), `"thumb": true`))
	f.serveRecord("samples", "sample", 7, record)
	s := f.source(nil)
	model, err := s.Details(bg, "sample", 7, "1")
	if err != nil {
		t.Fatal(err)
	}
	previews := previewsOf(model)
	if len(previews) == 0 {
		t.Fatalf("the fixture has no analysis with a preview: %s", canonical(t, model["sections"]))
	}
	want := views.AnalysesSection(parsed(t, record))["analyses"].([]map[string]any)
	if len(want) == 0 {
		t.Fatal("no analyses")
	}
	var analysis, attachment int64
	for a, at := range previews {
		analysis, attachment = a, at
	}
	png := tinyPNG()
	f.files[fmt.Sprintf("/api/v1/attachments/image/%d", attachment)] = fakeFile{ctype: "image/png", body: png}
	image, err := s.Preview(bg, PreviewAnalysis, analysis)
	if err != nil || image == nil || image.Mime != "image/png" {
		t.Fatalf("%v %+v", err, image)
	}
	// an analysis of a model nobody asked for has no preview
	if image, err := s.Preview(bg, PreviewAnalysis, analysis+100000); err != nil || image != nil {
		t.Fatalf("%v %+v", err, image)
	}
}

func TestPreviewsOfLeavesBrokenIdsOut(t *testing.T) {
	model := views.Model{"sections": []views.Section{
		{"kind": "fields"},
		{"kind": "analyses", "analyses": []map[string]any{
			{"id": json.Number("5"), "preview_attachment": int64(9)},
			{"id": "not a number", "preview_attachment": int64(1)},
			{"id": json.Number("6"), "preview_attachment": nil},
		}},
	}}
	got := previewsOf(model)
	if len(got) != 1 || got[5] != 9 {
		t.Fatalf("%v", got)
	}
}
