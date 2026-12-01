package eln

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// The live tests of the join (Source.Details) create what they open in the collection
// AIExamples/ChemAssistent tests with the ELN's REST API (as chemotion_api's save() does) and
// delete it again in t.Cleanup. Run: CHEMASSISTENT_ELN=1 go test ./internal/eln -run LiveDetails

// api sends a JSON request as the logged-in test user and decodes the answer (a JSON object).
func (l *liveELN) api(method, path string, body any) (int, map[string]any) {
	l.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			l.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	status, answer := l.send(method, path, reader, "application/json")
	var decoded map[string]any
	_ = json.Unmarshal(answer, &decoded)
	if decoded == nil {
		decoded = map[string]any{"_raw": string(answer)}
	}
	return status, decoded
}

func (l *liveELN) must(status int, answer map[string]any, what string, ok ...int) map[string]any {
	l.t.Helper()
	if len(ok) == 0 {
		ok = []int{http.StatusOK, http.StatusCreated}
	}
	for _, s := range ok {
		if status == s {
			return answer
		}
	}
	text, _ := json.Marshal(answer)
	if len(text) > 300 {
		text = text[:300]
	}
	l.t.Fatalf("%s: %d %s", what, status, text)
	return nil
}

// molecule makes (or finds) the molecule of a SMILES (POST /api/v1/molecules/smiles).
func (l *liveELN) molecule(smiles string) map[string]any {
	l.t.Helper()
	status, answer := l.api("POST", "/api/v1/molecules/smiles", map[string]any{"editor": "ketcher", "smiles": smiles})
	l.must(status, answer, "molecule "+smiles)
	if answer["id"] == nil {
		l.t.Fatalf("the server made no molecule of %s", smiles)
	}
	return answer
}

// sampleTemplate is chemotion_api's empty sample (empty_elements/sample.json).
func sampleTemplate() map[string]any {
	var t map[string]any
	_ = json.Unmarshal([]byte(`{"type":"sample","name":"","is_top_secret":false,"dry_solvent":false,"reference":false,"equivalent":0,
"external_label":"","target_amount_value":0,"target_amount_unit":"g","molarity_value":0,"molarity_unit":"M","metrics":"mmmm","purity":1,
"density":0,"coefficient":1,"solvent":[],"location":"","molfile":"","molecule_id":null,"description":"","molecule":{},"residues":[],
"elemental_compositions":[{"composition_type":"found","data":{}}],"imported_readout":"","attached_amount_mg":"","can_update":true,
"can_copy":false,"stereo":{"abs":"any","rel":"any"},"decoupled":false,"molecular_mass":0,"sum_formula":"","xref":{},
"inventory_sample":false,"is_new":true,"is_split":false,"position":0,"show_label":true,"real_amount_unit":"g","user_labels":[],
"gas_type":"off","weight_percentage":null,"sample_type":"Micromolecule","components":[],"ancestor_ids":[]}`), &t)
	return t
}

// newContainer is the empty root container with its analyses container (what a new element needs).
func newContainer() map[string]any {
	analyses := map[string]any{"name": "new", "children": []any{}, "attachments": []any{}, "is_deleted": false, "is_new": true, "description": "",
		"extended_metadata": map[string]any{"report": true}, "container_type": "analyses", "id": newUUID()}
	return map[string]any{"name": "new", "children": []any{analyses}, "attachments": []any{}, "is_deleted": false, "is_new": true, "description": "",
		"extended_metadata": map[string]any{"report": true}, "container_type": "root", "id": newUUID()}
}

// newSample creates a sample of a SMILES in the test collection; edit changes its JSON before it is sent.
// It is deleted again when the test ends. The answer's record is returned.
func (l *liveELN) newSample(smiles string, edit func(map[string]any)) map[string]any {
	l.t.Helper()
	mol := l.molecule(smiles)
	data := sampleTemplate()
	data["collection_id"] = l.collect
	data["container"] = newContainer()
	data["molecule"], data["molecule_id"], data["molfile"] = mol, mol["id"], mol["molfile"]
	if edit != nil {
		edit(data)
	}
	status, answer := l.api("POST", "/api/v1/samples/", data)
	l.must(status, answer, "creating the sample")
	record, _ := answer["sample"].(map[string]any)
	id, ok := asInt64(record["id"])
	if !ok {
		l.t.Fatalf("no sample id in the answer")
	}
	l.t.Cleanup(func() { l.deleteRecord("samples", id) })
	return record
}

// deleteRecord is DELETE /api/v1/<route>/<id> (samples).
func (l *liveELN) deleteRecord(route string, id int64) {
	l.t.Helper()
	if status, answer := l.send("DELETE", fmt.Sprintf("/api/v1/%s/%d", route, id), nil, ""); status != 200 {
		l.t.Errorf("could not delete %s %d: %d %.100s", route, id, status, answer)
	}
}

func modelRows(model views.Model, title string) map[string][2]string {
	out := map[string][2]string{}
	for _, s := range model["sections"].([]views.Section) {
		if s["title"] == title && s["kind"] == "fields" {
			for _, r := range s["rows"].([]map[string]any) {
				out[fmt.Sprint(r["label"])] = [2]string{fmt.Sprint(r["value"]), fmt.Sprint(r["unit"])}
			}
		}
	}
	return out
}

func modelSection(t *testing.T, model views.Model, title string) views.Section {
	t.Helper()
	for _, s := range model["sections"].([]views.Section) {
		if s["title"] == title {
			return s
		}
	}
	var titles []string
	for _, s := range model["sections"].([]views.Section) {
		titles = append(titles, fmt.Sprint(s["title"]))
	}
	t.Fatalf("no section %q (have %s)", title, strings.Join(titles, ", "))
	return nil
}

// test_details_through_the_real_helper
func TestLiveDetailsOfASample(t *testing.T) {
	l := newLiveELN(t)
	record := l.newSample("c1ccccc1C(=O)O", func(d map[string]any) {
		d["name"] = "Details test"
		d["target_amount_value"], d["target_amount_unit"] = 2.0, "g"
		d["purity"], d["density"] = 0.9, 1.2
		d["melting_point_lowerbound"], d["melting_point_upperbound"] = 121, 123
		d["description"] = "Made for the test."
		d["solvent"] = []any{map[string]any{"label": "Water", "smiles": "O", "inchikey": "XLYOFNOQVPJJNP-UHFFFAOYSA-N", "ratio": 1}}
	})
	id, _ := asInt64(record["id"])
	model, err := l.src.Details(bg, "sample", id, fmt.Sprint(l.collect))
	if err != nil {
		t.Fatal(err)
	}
	if model["title"] != "Details test" || fmt.Sprint(model["id"]) != fmt.Sprint(id) || model["type"] != "sample" {
		t.Fatalf("%v %v %v", model["title"], model["id"], model["type"])
	}
	if model["url"] != fmt.Sprintf("%s/mydb/collection/%d/sample/%d", l.cfg.URL, l.collect, id) || model["updated_at"] == "" {
		t.Fatalf("url %v updated_at %v", model["url"], model["updated_at"])
	}
	if image, ok := model["image"].(views.Image); !ok || image.Mime != "image/svg+xml" || !strings.Contains(image.Data, "<svg") {
		t.Fatalf("no structure image: %v (notes %v)", model["image"], model["notes"])
	}
	if got := modelRows(model, "Amount (target)")["Mass"]; got != [2]string{"2000", "mg"} {
		t.Fatalf("mass %v", got)
	}
	if got := modelRows(model, "Physical properties")["Melting point"]; got != [2]string{"121 – 123", "°C"} {
		t.Fatalf("melting point %v", got)
	}
	if modelSection(t, model, "Solvents")["rows"].([][]string)[0][0] != "Water" {
		t.Fatalf("solvents %v", modelSection(t, model, "Solvents"))
	}
	if modelSection(t, model, "Description")["text"] != "Made for the test." {
		t.Fatalf("description %v", modelSection(t, model, "Description"))
	}
	if again, err := l.src.Details(bg, "sample", id, ""); err != nil || again["url"] != "" {
		t.Fatalf("without a collection there is no url: %v %v", err, again["url"])
	}
	// a listing carries the cache key the panel uses
	page, err := l.src.Page(bg, Collection{ID: &l.collect}, "sample", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range page.Items {
		if row.ID == id {
			found = row.UpdatedAt != ""
		}
	}
	if !found {
		t.Fatal("the listed sample has no updated_at")
	}
	if stub, err := l.src.Details(bg, "vessel", 1, ""); err != nil || canonical(t, stub) != `{"id":1,"type":"vessel","unsupported":true}` {
		t.Fatalf("%v %v", err, stub)
	}
}

// reactionTemplate is chemotion_api's empty reaction (empty_elements/reaction.json).
func reactionTemplate() map[string]any {
	var t map[string]any
	_ = json.Unmarshal([]byte(`{"dangerous_products":"","research_plans":{},"conditions":"","description":{"ops":[{"insert":"\n"}]},
"duration":"","user_labels":[],"durationDisplay":{"dispUnit":"Hour(s)","dispValue":"","memUnit":"Hour(s)","memValue":null},
"literatures":{},"name":"","observation":{"ops":[{"insert":"\n"}]},"products":[],"purification":"","purification_solvents":[],
"reactants":[],"rf_value":0.0,"rxno":"","role":"","solvent":"","solvents":[],"status":"","starting_materials":[],
"temperature":{"valueUnit":"°C","userText":"","data":[]},"timestamp_start":"","timestamp_stop":"","tlc_description":"","tlc_solvents":"",
"type":"reaction","can_update":true,"can_copy":false,"variations":[],"vessel_size":{"amount":null,"unit":"ml"},"gaseous":false,
"concentration_mode":"solvents_only","reaction_type":"standard","lock_reaction_volume":false,"ph_operator":"=","ph_value":null,
"volume":null,"reactant_sbmm_samples":[],"weight_percentage":false}`), &t)
	return t
}

// material is a new sample inside a reaction (the web client sends them with the reaction).
func (l *liveELN) material(smiles, name string, position int, edit func(map[string]any)) map[string]any {
	mol := l.molecule(smiles)
	data := sampleTemplate()
	data["id"], data["collection_id"], data["container"] = newUUID(), l.collect, newContainer()
	data["molecule"], data["molecule_id"], data["molfile"] = mol, mol["id"], mol["molfile"]
	data["name"], data["position"], data["show_label"] = name, position, true
	for _, key := range []string{"attached_amount_mg", "can_copy", "can_update", "ancestor_ids"} {
		delete(data, key) // not columns of the samples table: a reaction's material refuses them
	}
	if edit != nil {
		edit(data)
	}
	return data
}

func TestLiveDetailsOfAReaction(t *testing.T) {
	l := newLiveELN(t)
	data := reactionTemplate()
	data["collection_id"], data["container"], data["name"] = l.collect, newContainer(), "Details test reaction"
	data["status"], data["purification"] = "Running", []any{"TLC"}
	data["description"] = map[string]any{"ops": []any{map[string]any{"insert": "Stir for 2 h.\n"}}}
	data["temperature"] = map[string]any{"valueUnit": "°C", "userText": "", "data": []any{map[string]any{"time": "00:30:00", "value": "80"}}}
	materials := map[string]any{"purification_solvents": []any{}}
	materials["starting_materials"] = []any{l.material("OC(=O)c1ccccc1", "", 0, func(m map[string]any) {
		m["reference"], m["equivalent"], m["target_amount_value"], m["target_amount_unit"] = true, 1, 1.0, "g"
	})}
	materials["reactants"] = []any{l.material("CCO", "", 0, func(m map[string]any) { m["equivalent"], m["target_amount_value"] = 2, 0.2 })}
	materials["products"] = []any{l.material("CCOC(=O)c1ccccc1", "", 0, func(m map[string]any) {
		m["target_amount_value"], m["target_amount_unit"], m["equivalent"] = 0.004, "mol", 0.5
	})}
	materials["solvents"] = []any{l.material("Cc1ccccc1", "Toluene", 0, func(m map[string]any) { m["external_label"] = "Toluene" })}
	data["materials"] = materials
	status, answer := l.api("POST", "/api/v1/reactions/", data)
	l.must(status, answer, "creating the reaction")
	reaction, _ := answer["reaction"].(map[string]any)
	id, ok := asInt64(reaction["id"])
	if !ok {
		t.Fatal("no reaction id in the answer")
	}
	var materialIDs []any
	for _, role := range []string{"starting_materials", "reactants", "products", "solvents"} {
		list, _ := reaction[role].([]any)
		for _, m := range list {
			if mid, ok := asInt64(m.(map[string]any)["id"]); ok {
				materialIDs = append(materialIDs, mid)
			}
		}
	}
	// reactions (and their material samples) go with the ELN's "delete selection"
	t.Cleanup(func() { l.removeReaction(id, materialIDs) })
	if len(materialIDs) != 4 {
		t.Fatalf("the reaction has %d materials, not 4", len(materialIDs))
	}

	model, err := l.src.Details(bg, "reaction", id, fmt.Sprint(l.collect))
	if err != nil {
		t.Fatal(err)
	}
	if model["title"] != "Details test reaction" || fmt.Sprint(model["id"]) != fmt.Sprint(id) {
		t.Fatalf("%v %v", model["title"], model["id"])
	}
	if model["url"] != fmt.Sprintf("%s/mydb/collection/%d/reaction/%d", l.cfg.URL, l.collect, id) {
		t.Fatalf("url %v", model["url"])
	}
	if image, ok := model["image"].(views.Image); !ok || image.Mime != "image/svg+xml" || !strings.Contains(image.Data, "<svg") {
		t.Fatalf("no scheme image: %v (notes %v)", model["image"], model["notes"])
	}
	start := modelSection(t, model, "Starting materials")
	startRow := start["rows"].([][]string)[0]
	if strings.ToLower(startRow[1]) != "benzoic acid" || startRow[4] != "1000 mg" {
		t.Fatalf("starting material %v", startRow)
	}
	startTarget := start["targets"].([]views.Target)[0]
	if !contains(materialIDStrings(materialIDs), fmt.Sprint(startTarget["id"])) {
		t.Fatalf("target %v is none of the materials %v", startTarget, materialIDs)
	}
	products := modelSection(t, model, "Products")["rows"].([][]string)[0]
	if !strings.HasSuffix(products[len(products)-1], " %") {
		t.Fatalf("product %v", products)
	}
	if modelSection(t, model, "Solvents")["rows"].([][]string)[0][1] != "Toluene" {
		t.Fatalf("solvents %v", modelSection(t, model, "Solvents"))
	}
	if got := modelRows(model, "Reaction")["Temperature"]; got != [2]string{"80", "°C"} {
		t.Fatalf("temperature %v", got)
	}
	if modelSection(t, model, "Description")["text"] != "Stir for 2 h." {
		t.Fatalf("description %v", modelSection(t, model, "Description"))
	}
	// the material's own sample opens through the same source
	targetID, _ := anyInt64(startTarget["id"])
	sample, err := l.src.Details(bg, "sample", targetID, fmt.Sprint(l.collect))
	if err != nil || strings.ToLower(fmt.Sprint(sample["title"])) != "benzoic acid" || sample["type"] != "sample" {
		t.Fatalf("%v %v", err, sample["title"])
	}
}

func materialIDStrings(ids []any) []string {
	var out []string
	for _, id := range ids {
		out = append(out, fmt.Sprint(id))
	}
	return out
}

// removeReaction deletes a reaction with its material samples (DELETE /api/v1/ui_state).
func (l *liveELN) removeReaction(id int64, materials []any) {
	l.t.Helper()
	body := map[string]any{"reaction": map[string]any{"checkedAll": false, "checkedIds": []any{id}, "uncheckedIds": []any{}},
		"sample":            map[string]any{"checkedAll": false, "checkedIds": materials, "uncheckedIds": []any{}},
		"currentCollection": map[string]any{"id": l.collect}, "options": map[string]any{"deleteSubsamples": true}, "selecteds": []any{}}
	if status, answer := l.api("DELETE", "/api/v1/ui_state", body); status != 200 {
		l.t.Errorf("could not delete reaction %d: %d %v", id, status, answer)
	}
}

// klass reads a generic element class (the web client's GET klass.json?name=).
func (l *liveELN) klass(name string) map[string]any {
	l.t.Helper()
	var res struct {
		Klass map[string]any `json:"klass"`
	}
	if _, err := l.cli.getJSON(bg, "/api/v1/generic_elements/klass.json?name="+name, nil, "", &res); err != nil || res.Klass == nil {
		l.t.Skipf("the test instance has no generic type '%s': %v", name, err)
	}
	return res.Klass
}

// deepCopy copies decoded JSON.
func deepCopy(v map[string]any) map[string]any {
	raw, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// field finds a field of a layer of decoded properties by its name.
func field(t *testing.T, props map[string]any, layer, name string) map[string]any {
	t.Helper()
	fields, _ := props["layers"].(map[string]any)[layer].(map[string]any)["fields"].([]any)
	for _, f := range fields {
		if m := f.(map[string]any); m["field"] == name {
			return m
		}
	}
	t.Fatalf("no field %s in layer %s", name, layer)
	return nil
}

// newGeneric creates a generic element of the class `typeName` (as the web client does, with the
// class's released layers) and returns its id; edit fills the properties. Deleted again by t.Cleanup.
func (l *liveELN) newGeneric(typeName, name string, edit func(props map[string]any)) int64 {
	l.t.Helper()
	k := l.klass(typeName)
	release := k["properties_release"].(map[string]any)
	props := deepCopy(release)
	layers, _ := props["layers"].(map[string]any)
	for key, layer := range layers {
		if m, _ := layer.(map[string]any); m["wf"] == true {
			delete(layers, key)
		} else {
			m["ai"] = []any{}
		}
	}
	if edit != nil {
		edit(props)
	}
	body := map[string]any{"type": typeName, "is_new": true, "name": name, "can_copy": true, "klassType": "GenericEl",
		"element_klass": k, "element_klass_id": k["id"], "properties": props, "properties_release": release, "attachments": []any{},
		"files": []any{}, "container": newContainer(), "collection_id": l.collect, "short_label": "GOTRY-1", "segments": []any{}}
	status, answer := l.api("POST", "/api/v1/generic_elements", body)
	l.must(status, answer, "creating the "+typeName)
	element, _ := answer["element"].(map[string]any)
	id, ok := asInt64(element["id"])
	if !ok {
		l.t.Fatal("no element id in the answer")
	}
	l.t.Cleanup(func() { l.remove(typeName, id) })
	return id
}

// test_generic_element_and_segment_through_the_real_helper
func TestLiveDetailsOfAGenericElementAndASegment(t *testing.T) {
	l := newLiveELN(t)
	l.klass("try")
	id := l.newGeneric("try", "Generic details test", func(props map[string]any) {
		field(t, props, "one", "Name")["value"] = "Hello"
		table := field(t, props, "one", "Table")
		row := map[string]any{"id": newUUID()}
		for _, sub := range table["sub_fields"].([]any) {
			s := sub.(map[string]any)
			row[fmt.Sprint(s["id"])] = map[string]string{"Col 1": "x", "Col 2": "y"}[fmt.Sprint(s["col_name"])]
		}
		table["sub_values"] = []any{row}
	})
	model, err := l.src.Details(bg, "try", id, fmt.Sprint(l.collect))
	if err != nil {
		t.Fatal(err)
	}
	if model["type"] != "try" || fmt.Sprint(model["id"]) != fmt.Sprint(id) || model["title"] != "Generic details test" {
		t.Fatalf("%v %v %v", model["type"], model["id"], model["title"])
	}
	if sub := fmt.Sprint(model["subtitle"]); !strings.HasPrefix(sub, "Tryout · ") || !strings.HasSuffix(sub, "version 1.0") {
		t.Fatalf("subtitle %q", sub)
	}
	if model["url"] != fmt.Sprintf("%s/mydb/collection/%d/try/%d", l.cfg.URL, l.collect, id) {
		t.Fatalf("url %v", model["url"])
	}
	if got := modelRows(model, "Nr. 1")["Name"]; got != [2]string{"Hello", ""} {
		t.Fatalf("name %v", got)
	}
	if rows := modelSection(t, model, "Nr. 1 · Table")["rows"].([][]string); len(rows) != 1 || rows[0][0] != "x" || rows[0][1] != "y" {
		t.Fatalf("table %v", rows)
	}
	// the id of an element of another type: the server looks it up by id alone
	if _, err := l.src.Details(bg, "wrk", id, fmt.Sprint(l.collect)); err == nil || !strings.Contains(strings.ToLower(err.Error()), "type") {
		t.Fatalf("wrong type: %v", err)
	}
	if stub, err := l.src.Details(bg, "vessel", 1, ""); err != nil || canonical(t, stub) != `{"id":1,"type":"vessel","unsupported":true}` {
		t.Fatalf("%v %v", err, stub)
	}
}

func TestLiveDetailsOfASampleWithASegment(t *testing.T) {
	l := newLiveELN(t)
	var res struct {
		Klass []map[string]any `json:"klass"`
	}
	if _, err := l.cli.getJSON(bg, "/api/v1/segments/klasses.json", nil, "", &res); err != nil {
		t.Skipf("no segment classes: %v", err)
	}
	var seg map[string]any
	for _, k := range res.Klass {
		if k["label"] == "ApiTester" && fmt.Sprint(k["element_klass"].(map[string]any)["name"]) == "sample" {
			seg = k
		}
	}
	if seg == nil {
		t.Skip("the test instance has no generic segment ApiTester for samples")
	}
	properties := deepCopy(seg["properties_release"].(map[string]any))
	field(t, properties, "one", "Text")["value"] = "segment text"
	record := l.newSample("CCO", func(d map[string]any) {
		d["segments"] = []any{map[string]any{"segment_klass_id": seg["id"], "klassType": "Segment", "is_new": true, "id": newUUID(),
			"properties": properties, "properties_release": seg["properties_release"]}}
	})
	id, _ := asInt64(record["id"])
	model, err := l.src.Details(bg, "sample", id, fmt.Sprint(l.collect))
	if err != nil {
		t.Fatal(err)
	}
	if got := modelRows(model, "ApiTester · One"); len(got) != 1 || got["Text"] != [2]string{"segment text", ""} {
		t.Fatalf("segment rows %v", got)
	}
	sections := model["sections"].([]views.Section)
	if model["title"] != "ethanol" || fmt.Sprint(sections[len(sections)-1]["title"]) != "ApiTester · One" {
		t.Fatalf("title %v, last section %v", model["title"], sections[len(sections)-1]["title"])
	}
}

// uploadChunked uploads a file the way the web client and chemotion_api do (upload_chunk, then
// upload_chunk_complete with the MD5) and returns the attachment record for a dataset.
func (l *liveELN) uploadChunked(name, mime string, content []byte) map[string]any {
	l.t.Helper()
	key := newUUID()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	_ = form.WriteField("key", key)
	_ = form.WriteField("counter", "0")
	part, _ := form.CreateFormFile("file", name)
	_, _ = part.Write(content)
	_ = form.Close()
	if status, answer := l.send("POST", "/api/v1/attachments/upload_chunk", &buf, form.FormDataContentType()); status != 200 && status != 201 {
		l.t.Fatalf("upload_chunk: %d %.100s", status, answer)
	}
	sum := md5.Sum(content)
	var done bytes.Buffer
	form = multipart.NewWriter(&done)
	_ = form.WriteField("key", key)
	_ = form.WriteField("filename", name)
	_ = form.WriteField("checksum", hex.EncodeToString(sum[:]))
	_ = form.Close()
	if status, answer := l.send("POST", "/api/v1/attachments/upload_chunk_complete", &done, form.FormDataContentType()); status != 200 && status != 201 {
		l.t.Fatalf("upload_chunk_complete: %d %.100s", status, answer)
	}
	compact := fmt.Sprintf(`{"file":{"preview":"%s/images/wild_card/not_available.svg"},"name":%q,"filename":%q,"is_deleted":false,`+
		`"_preview":"/images/wild_card/not_available.svg","is_image_field":%v,"filesize":%d,"id":%q,"is_new":true}`,
		l.cfg.URL, name, name, strings.HasSuffix(name, ".png"), len(content), key)
	checksum := sha256.Sum256([]byte(compact))
	var record map[string]any
	_ = json.Unmarshal([]byte(compact), &record)
	record["_checksum"], record["identifier"] = hex.EncodeToString(checksum[:]), key
	return record
}

func newDataset(name string, attachment map[string]any) map[string]any {
	return map[string]any{"name": name, "children": []any{}, "attachments": []any{attachment}, "is_deleted": false, "description": "",
		"extended_metadata": map[string]any{"report": true}, "container_type": "dataset", "id": newUUID(), "is_new": true}
}

// test_analyses_through_the_real_helper
func TestLiveDetailsOfAnalysesWithPreviewAndDownload(t *testing.T) {
	l := newLiveELN(t)
	record := l.newSample("CCO", func(d map[string]any) { d["name"] = "Analyses test" })
	id, _ := asInt64(record["id"])
	csv := []byte("x,y\n1,2\n3,4\n")
	picture := tinyPNG()
	root, _ := record["container"].(map[string]any)
	var analysesBox map[string]any
	for _, c := range root["children"].([]any) {
		if m := c.(map[string]any); m["container_type"] == "analyses" {
			analysesBox = m
		}
	}
	if analysesBox == nil {
		t.Fatal("the sample has no analyses container")
	}
	analysis := map[string]any{"name": "NMR 1", "container_type": "analysis", "is_deleted": false, "is_new": true, "id": newUUID(),
		"description": "Looks fine", "attachments": []any{},
		"extended_metadata": map[string]any{"report": true, "kind": "CHMO:0000593 | 1H NMR", "status": "Confirmed",
			"content": map[string]any{"ops": []any{map[string]any{"insert": "\n"}}}, "index": 1},
		"children": []any{newDataset("data.csv", l.uploadChunked("data.csv", "text/csv", csv)),
			newDataset("pic.png", l.uploadChunked("pic.png", "image/png", picture))}}
	analysesBox["children"] = append(analysesBox["children"].([]any), analysis)
	status, answer := l.api("PUT", "/api/v1/containers/container", map[string]any{"container": root})
	l.must(status, answer, "saving the analyses")

	model, err := l.src.Details(bg, "sample", id, fmt.Sprint(l.collect))
	if err != nil {
		t.Fatal(err)
	}
	section := modelSection(t, model, "Analyses")
	list := section["analyses"].([]map[string]any)
	if len(list) != 1 {
		t.Fatalf("%d analyses", len(list))
	}
	found := list[0]
	if found["name"] != "NMR 1" || found["kind"] != "1H NMR" || found["status"] != "Confirmed" || found["text"] != "Looks fine" {
		t.Fatalf("analysis %v", found)
	}
	files := map[string]map[string]any{}
	datasets := found["datasets"].([]map[string]any)
	for _, d := range datasets {
		for _, f := range d["files"].([]map[string]any) {
			files[fmt.Sprint(f["name"])] = f
		}
	}
	if files["data.csv"]["size"] != int64(len(csv)) || files["data.csv"]["mime"] != "text/csv" {
		t.Fatalf("csv %v", files["data.csv"])
	}
	if files["pic.png"]["thumb"] != true || files["data.csv"]["thumb"] != false || len(datasets) != 2 {
		t.Fatalf("thumbs %v %v", files["pic.png"], files["data.csv"])
	}

	// the preview of the picture (the server made no thumbnail: the image route answers)
	picID, _ := anyInt64(files["pic.png"]["id"])
	csvID, _ := anyInt64(files["data.csv"]["id"])
	image, err := l.src.Preview(bg, PreviewAttachment, picID)
	if err != nil || image == nil || image.Mime != "image/png" {
		t.Fatalf("%v %+v", err, image)
	}
	if decoded, _ := base64.StdEncoding.DecodeString(image.Data); !bytes.Equal(decoded, picture) {
		t.Fatal("the preview is not the picture")
	}
	if none, err := l.src.Preview(bg, PreviewAttachment, csvID); err != nil || none != nil {
		t.Fatalf("a csv has no preview: %v %+v", err, none)
	}
	// Details fed RememberPreviews: the analysis answers with its preview (or has none)
	analysisID, _ := anyInt64(found["id"])
	if preview, err := l.src.Preview(bg, PreviewAnalysis, analysisID); err != nil || (preview != nil) != (found["preview"] == true) {
		t.Fatalf("analysis preview %v %+v (model says %v)", err, preview, found["preview"])
	}

	// download: the content arrives, a limit below the size writes nothing
	dir := t.TempDir()
	target := filepath.Join(dir, "out", "nested", "data.csv")
	got, err := l.src.Download(bg, csvID, target, views.MaxDownloadBytes)
	if err != nil || got.Path != target || got.Size != int64(len(csv)) {
		t.Fatalf("%v %+v", err, got)
	}
	if content, _ := os.ReadFile(target); !bytes.Equal(content, csv) {
		t.Fatalf("content %q", content)
	}
	refused := filepath.Join(dir, "refused.csv")
	if _, err := l.src.Download(bg, csvID, refused, 5); err == nil || !strings.Contains(err.Error(), "12 B") || !strings.Contains(err.Error(), "limit of 5 B") {
		t.Fatalf("limit: %v", err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "refused*")); len(leftovers) != 0 {
		t.Fatalf("left over: %v", leftovers)
	}
	none := filepath.Join(dir, "none.bin")
	if _, err := l.src.Download(bg, 99999999, none, NoLimit); err == nil {
		t.Fatal("a missing attachment must fail")
	}
	if _, err := os.Stat(none); err == nil {
		t.Fatal("nothing may be written for a missing attachment")
	}
}
