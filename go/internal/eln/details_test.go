package eln

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

var sample5 = map[string]any{"id": 5.0, "short_label": "S-5", "name": "Ethanol", "molecule_name_hash": "x",
	"molecule": map[string]any{"molecular_weight": 46.07, "molecule_svg_file": "mol.svg"}}

func answer(key string, record map[string]any) map[string]any {
	return map[string]any{key: record, "attachments": []any{map[string]any{"id": 1.0}}}
}

func TestDetailsRawOfASample(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.details["samples/5"] = answer("sample", sample5)
	raw, err := f.source(nil).DetailsRaw(bg, "sample", 5, "10")
	if err != nil {
		t.Fatal(err)
	}
	if raw.Type != "sample" || raw.Unsupported || raw.Class != nil || raw.URL != f.URL+"/mydb/collection/10/sample/5" {
		t.Fatalf("%+v", raw)
	}
	if raw.Data["name"] != "Ethanol" || raw.Attachments == nil {
		t.Fatalf("%+v", raw)
	}
	raw, _ = f.source(nil).DetailsRaw(bg, "sample", 5, "")
	if raw.URL != "" {
		t.Fatal("no collection, no url")
	}
	for _, r := range f.log() {
		if !strings.HasPrefix(r, "GET ") && r != "POST /api/v1/public/token" {
			t.Fatalf("not a read: %s", r)
		}
	}
}

func TestDetailsRawRoutesPerType(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.classes = append(f.classes,
		map[string]any{"name": "cell_line", "label": "Cell line", "is_generic": false, "is_active": true},
		map[string]any{"name": "sequence_based_macromolecule_sample", "label": "SBMM", "is_generic": false},
		map[string]any{"name": "device_description", "label": "Device", "is_generic": false},
		map[string]any{"name": "research_plan", "label": "Research plan", "is_generic": false},
		map[string]any{"name": "wellplate", "label": "Wellplate"}, map[string]any{"name": "screen", "label": "Screen"})
	f.details["reactions/3"] = answer("reaction", map[string]any{"id": 3.0})
	f.details["cell_lines/4"] = map[string]any{"id": 4.0, "cellline_material": map[string]any{"name": "HeLa"}} // bare record
	f.details["research_plans/5"] = answer("research_plan", map[string]any{"id": 5.0})
	f.details["wellplates/6"] = answer("wellplate", map[string]any{"id": 6.0})
	f.details["screens/7"] = answer("screen", map[string]any{"id": 7.0})
	f.details["device_descriptions/8"] = answer("device_description", map[string]any{"id": 8.0})
	f.details["sequence_based_macromolecule_samples/9"] = answer("sequence_based_macromolecule_sample", map[string]any{"id": 9.0})
	s := f.source(nil)
	for typ, id := range map[string]int64{"reaction": 3, "cell_line": 4, "research_plan": 5, "wellplate": 6, "screen": 7,
		"device_description": 8, "sequence_based_macromolecule_sample": 9} {
		raw, err := s.DetailsRaw(bg, typ, id, "1")
		if err != nil || raw.Unsupported || fmt.Sprint(raw.Data["id"]) != fmt.Sprint(id) {
			t.Fatalf("%s: %v %+v", typ, err, raw)
		}
	}
	if raw, _ := s.DetailsRaw(bg, "cell_line", 4, ""); raw.Data["cellline_material"] == nil {
		t.Fatal("a cell line's answer is the record itself")
	}
}

// ELN 3.1 has no cell lines, device descriptions or SBMM: no view there.
func TestDetailsRawBuiltinsOfTheOlderLine(t *testing.T) {
	f := newFake(t, "3.1.2")
	f.classes = append(f.classes, map[string]any{"name": "cell_line", "label": "Cell line"})
	raw, err := f.source(nil).DetailsRaw(bg, "cell_line", 4, "1")
	if err != nil || !raw.Unsupported || raw.Data["id"] != 4.0 {
		t.Fatalf("%v %+v", err, raw)
	}
	f.details["samples/5"] = answer("sample", sample5)
	if raw, err := f.source(nil).DetailsRaw(bg, "sample", 5, ""); err != nil || raw.Unsupported {
		t.Fatalf("%v %+v", err, raw)
	}
}

// test_details_of_an_unsupported_type_is_the_stub: not generic on the server (this takes a login).
func TestDetailsRawOfAnUnsupportedType(t *testing.T) {
	f := newFake(t, "4.0.2")
	s := f.source(nil)
	raw, err := s.DetailsRaw(bg, "vessel", 3, "")
	if err != nil || !raw.Unsupported || raw.Data["id"] != 3.0 || raw.Type != "vessel" {
		t.Fatalf("%v %+v", err, raw)
	}
	if f.posts != 1 || f.count("GET /api/v1/generic_elements/klasses.json") != 1 {
		t.Fatalf("it looks at the server's types: %v", f.log())
	}
	for _, r := range f.log() {
		if strings.Contains(r, "vessel") {
			t.Fatalf("no request for it: %s", r)
		}
	}
	// A built-in type the server does not list is an error, not a stub.
	f.classes = f.classes[:1]
	_, err = s.DetailsRaw(bg, "wellplate", 1, "")
	wantError(t, err, `The server has no element type "wellplate"`)
}

// test_details_of_a_generic_element_come_from_its_layers
func TestDetailsRawOfAGenericElement(t *testing.T) {
	f := newFake(t, "4.0.2")
	layer := map[string]any{"key": "one", "label": "Nr 1", "position": 10.0}
	f.details["generic_elements/4"] = answer("element", map[string]any{"id": 4.0, "type": "wrk", "name": "Run 4", "short_label": "API-WRK4",
		"properties": map[string]any{"layers": map[string]any{"one": layer}}})
	f.details["generic_elements/5"] = answer("element", map[string]any{"id": 5.0, "name": "other",
		"element_klass": map[string]any{"name": "alpha"}})
	f.details["generic_elements/6"] = answer("element", map[string]any{"id": 6.0, "name": "Alpha one",
		"element_klass": map[string]any{"name": "alpha", "label": "Alpha"}})
	s := f.source(nil)
	raw, err := s.DetailsRaw(bg, "wrk", 4, "10")
	if err != nil {
		t.Fatal(err)
	}
	if raw.URL != f.URL+"/mydb/collection/10/wrk/4" || raw.Unsupported {
		t.Fatalf("%+v", raw)
	}
	if raw.Class["name"] != "wrk" || raw.Class["label"] != "Workflow" {
		t.Fatalf("class %+v", raw.Class)
	}
	if _, has := raw.Class["properties_template"]; has {
		t.Fatal("the template is left out")
	}
	// The class goes into the element's JSON when it has none (the label comes from all_classes).
	if kl, _ := raw.Data["element_klass"].(map[string]any); kl["label"] != "Workflow" {
		t.Fatalf("data %+v", raw.Data)
	}
	// The server looks a generic element up by id alone: an element of another type is refused.
	_, err = s.DetailsRaw(bg, "wrk", 5, "")
	wantError(t, err, `Element 5 is a "alpha", not a "wrk"`)
	// The element's own class stays.
	raw, err = s.DetailsRaw(bg, "alpha", 6, "")
	if err != nil || !reflect.DeepEqual(plainKlass(raw.Data["element_klass"]), map[string]any{"name": "alpha", "label": "Alpha"}) {
		t.Fatalf("%v %+v", err, raw)
	}
	// An inactive class and the pseudo class are no view.
	if raw, _ := s.DetailsRaw(bg, "generic_element", 4, ""); !raw.Unsupported {
		t.Fatal("the pseudo class")
	}
}

// test_details_errors_are_readable_and_a_401_logs_in_again
func TestDetailsErrorsAreReadableAnd401LogsInAgain(t *testing.T) {
	f := newFake(t, "4.0.2")
	s := f.source(nil)
	_, err := s.DetailsRaw(bg, "sample", 404, "")
	wantError(t, err, "Chemotion answered with an error: 404 -> ")
	wantError(t, err, "[GET "+f.URL+"/api/v1/samples/404.json] (loading sample 404)")
	f.details["samples/5"] = answer("sample", sample5)
	f.unauthorized = 1
	raw, err := s.DetailsRaw(bg, "sample", 5, "")
	if err != nil || raw.Data["name"] != "Ethanol" || f.posts != 2 {
		t.Fatalf("%v %+v %d", err, raw, f.posts)
	}
	f.details["samples/6"] = map[string]any{"nothing": 1.0}
	_, err = s.DetailsRaw(bg, "sample", 6, "")
	wantError(t, err, `the answer has no "sample"`)
}

// -- images ------------------------------------------------------------------------------

// test_details_of_a_sample_with_the_molecule_image and the other image tests
func TestImagesSVGAreTextOthersAreBase64(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/images/molecules/mol.svg"] = fakeFile{body: []byte("<svg>mol</svg>")}
	f.files["/images/reactions/r.png"] = fakeFile{body: []byte("\x89PNG\r\n"), ctype: "image/png; charset=binary"}
	f.files["/images/reactions/r.jpg"] = fakeFile{body: []byte("jpg"), ctype: "application/octet-stream"}
	f.files["/images/reactions/r"] = fakeFile{body: []byte("data")}
	f.files["/images/reactions/typed"] = fakeFile{body: []byte("<svg/>"), ctype: "image/svg+xml"}
	f.files["/images/reactions/bad.svg"] = fakeFile{body: []byte("<svg>\xff</svg>")}
	s := f.source(nil)
	img, err := s.Image(bg, "/images/molecules/mol.svg")
	if err != nil || img != (Image{Mime: "image/svg+xml", Data: "<svg>mol</svg>"}) {
		t.Fatalf("%v %+v", err, img)
	}
	img, _ = s.Image(bg, "/images/reactions/r.png")
	if img != (Image{Mime: "image/png", Data: "iVBORw0K", Encoding: "base64"}) {
		t.Fatalf("%+v", img)
	}
	img, _ = s.Image(bg, "/images/reactions/r.jpg") // an unusable header: the extension decides
	if img.Mime != "image/jpeg" || img.Encoding != "base64" {
		t.Fatalf("%+v", img)
	}
	img, _ = s.Image(bg, "/images/reactions/typed")
	if img.Mime != ImageMime || img.Data != "<svg/>" {
		t.Fatalf("%+v", img)
	}
	img, _ = s.Image(bg, "/images/reactions/bad.svg")
	if img.Data != "<svg>�</svg>" {
		t.Fatalf("%q", img.Data)
	}
	_, err = s.Image(bg, "/images/reactions/r") // no known type and a name without an extension
	if !errors.Is(err, ErrUnsupportedImage) {
		t.Fatalf("%v", err)
	}
	for _, r := range f.log() {
		if strings.HasPrefix(r, "POST") || strings.HasPrefix(r, "PUT") || strings.HasPrefix(r, "DELETE") {
			if r != "POST /api/v1/public/token" {
				t.Fatalf("not a read: %s", r)
			}
		}
	}
}

func TestLoadImagesLeavesFailuresAsNotes(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/images/reactions/r.svg"] = fakeFile{body: []byte("<svg>scheme</svg>")}
	f.files["/images/reactions/big.svg"] = fakeFile{body: []byte(strings.Repeat("x", MaxImageBytes+1))}
	f.files["/images/reactions/r"] = fakeFile{body: []byte("data")}
	s := f.source(nil)
	images, notes, err := s.LoadImages(bg, "reaction", map[string]string{"scheme": "/images/reactions/r.svg"})
	if err != nil || len(notes) != 0 || images["scheme"].Data != "<svg>scheme</svg>" {
		t.Fatalf("%v %v %+v", err, notes, images)
	}
	images, notes, err = s.LoadImages(bg, "reaction", map[string]string{"scheme": "/images/reactions/gone.svg"}) // 404
	if err != nil || len(images) != 0 || !reflect.DeepEqual(notes, []string{"The scheme image could not be loaded."}) {
		t.Fatalf("%v %v %+v", err, notes, images)
	}
	_, notes, _ = s.LoadImages(bg, "reaction", map[string]string{"scheme": "/images/reactions/big.svg"})
	if !reflect.DeepEqual(notes, []string{"The scheme image is larger than 2 MB and is not shown."}) {
		t.Fatalf("%v", notes)
	}
	_, notes, _ = s.LoadImages(bg, "sample", map[string]string{"image": "/images/reactions/r"})
	if !reflect.DeepEqual(notes, []string{"The structure image could not be loaded."}) {
		t.Fatalf("%v", notes)
	}
	_, notes, _ = s.LoadImages(bg, "research_plan", map[string]string{"img_0": "/images/gone.png", "image": "/x"})
	if !reflect.DeepEqual(notes, []string{"The element image could not be loaded.", "The img_0 image could not be loaded."}) {
		t.Fatalf("%v", notes)
	}
	// A 401 logs in again; the whole load runs once more.
	f.unauthorized = 1
	images, _, err = s.LoadImages(bg, "reaction", map[string]string{"scheme": "/images/reactions/r.svg"})
	if err != nil || images["scheme"].Data == "" || f.posts != 2 {
		t.Fatalf("%v %+v %d", err, images, f.posts)
	}
}

// plainKlass is a decoded object without the key order views.ParseJSON records.
func plainKlass(v any) map[string]any {
	out := map[string]any{}
	m, _ := v.(map[string]any)
	for k, x := range m {
		if k != views.OrderKey {
			out[k] = x
		}
	}
	return out
}
