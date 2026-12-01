package eln

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// Live tests run against the local test instance (docker, ELN 4.0.x):
//
//	CHEMASSISTENT_ELN=1 go test ./internal/eln -run Live
//
// URL and login come from chemotionapi's test config (CHEMASSISTENT_ELN_CONFIG, default
// ~/Deveolop/KIT/chemotionapi/tests/config.json); they are read here and never printed.
// Only GET requests are made, besides the password login.
func liveConfig(t *testing.T) config.Config {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_ELN=1 to run the live tests against the Chemotion test instance")
	}
	path := os.Getenv("CHEMASSISTENT_ELN_CONFIG")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, "Deveolop", "KIT", "chemotionapi", "tests", "config.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("no test config: %v", err)
	}
	var data struct {
		URL  string `json:"ELN_URL"`
		User string `json:"ELN_USER"`
		Pass string `json:"ELN_PASS"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.URL == "" {
		t.Skip("the test config is unusable")
	}
	return config.Config{URL: data.URL, User: data.User, Password: data.Pass, VerifyTLS: true}
}

func liveSource(t *testing.T, edit func(*config.Config)) *Source {
	cfg := liveConfig(t)
	if edit != nil {
		edit(&cfg)
	}
	return NewSource(Options{LoadConfig: func() (config.Config, error) { return cfg, nil },
		SaveSetting: func(string, any) error { return nil }, Installed: func() string { return "" }})
}

func TestLiveReadingEveryType(t *testing.T) {
	s := liveSource(t, nil)
	nodes, err := s.Collections(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) < 2 || nodes[0].Label != AllLabel || nodes[0].ID == nil || nodes[0].URL == "" {
		t.Fatalf("tree: %v", labels(nodes))
	}
	types, err := s.Types(bg)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]TypeInfo{}
	for _, ty := range types {
		names[ty.Name] = ty
	}
	if _, ok := names["sample"]; !ok || PseudoTypes["sample"] || names["generic_element"].Name != "" {
		t.Fatalf("types %v", names)
	}
	loaded := 0
	for _, ty := range types {
		page, err := s.Page(bg, nodes[0].Ref(), ty.Name, 1, PerPage)
		if err != nil {
			t.Fatalf("%s: %v", ty.Name, err)
		}
		if len(page.Items) > PerPage || page.Total < len(page.Items) {
			t.Fatalf("%s: %+v", ty.Name, page)
		}
		if len(page.Items) == 0 {
			continue
		}
		row := page.Items[0]
		if row.Type != ty.Name || row.ID == 0 || !strings.HasPrefix(row.URL, nodes[0].URL[:strings.Index(nodes[0].URL, "/mydb")]+"/mydb/collection/") {
			t.Fatalf("%s: row %+v", ty.Name, row)
		}
		raw, err := s.DetailsRaw(bg, ty.Name, row.ID, "1")
		if err != nil {
			t.Fatalf("%s %d: %v", ty.Name, row.ID, err)
		}
		if raw.Unsupported || raw.Data["id"] == nil || (ty.Generic && raw.Class == nil) {
			t.Fatalf("%s: %+v", ty.Name, raw)
		}
		loaded++
		t.Logf("%s: %d in All, detail has %d keys", ty.Name, page.Total, len(raw.Data))
		// The structure / scheme file of a sample, by its path (this instance may lack the file).
		if ty.Name == "sample" {
			refs := map[string]string{}
			if mol, _ := raw.Data["molecule"].(map[string]any); mol != nil {
				if file, _ := mol["molecule_svg_file"].(string); file != "" {
					refs["image"] = "/images/molecules/" + file
				}
			}
			images, notes, err := s.LoadImages(bg, "sample", refs)
			if err != nil || len(images)+len(notes) != len(refs) {
				t.Fatalf("images %v notes %v: %v", images, notes, err)
			}
			for _, img := range images {
				if img.Mime != ImageMime || !strings.Contains(img.Data, "<svg") {
					t.Fatalf("%+v", img)
				}
			}
			t.Logf("structure images: %d loaded, notes %v", len(images), notes)
		}
	}
	if loaded == 0 {
		t.Skip("the instance has no elements")
	}
	if _, _, err := s.LoadImages(bg, "sample", map[string]string{"image": "/images/molecules/none.svg"}); err != nil {
		t.Fatal(err) // a missing image is a note, not an error
	}
}

func TestLiveLoginPaths(t *testing.T) {
	// A refused token falls back to the password.
	s := liveSource(t, func(c *config.Config) { c.ChemotionToken = "chemtoken_refused" })
	if _, err := s.Collections(bg); err != nil {
		t.Fatalf("token refused, password given: %v", err)
	}
	// ... and is a login failure without one.
	s = liveSource(t, func(c *config.Config) { c.ChemotionToken, c.User, c.Password = "chemtoken_refused", "", "" })
	_, err := s.Collections(bg)
	wantError(t, err, LoginFailed)
	s = liveSource(t, func(c *config.Config) { c.Password += "-wrong" })
	_, err = s.Collections(bg)
	wantError(t, err, LoginFailed)
	// A wrong URL is a connection error naming it.
	s = liveSource(t, func(c *config.Config) { c.URL = "http://127.0.0.1:1" })
	_, err = s.Collections(bg)
	wantError(t, err, "Cannot connect to Chemotion at http://127.0.0.1:1")
}

// -- an attachment to download: a generic element created in the test collection and deleted again --

const testElementName = "ChemAssistent Go test"

type liveELN struct {
	t       *testing.T
	cfg     config.Config
	cli     *Client
	src     *Source
	collect int64
}

func newLiveELN(t *testing.T) *liveELN {
	s := liveSource(t, nil)
	nodes, err := s.Collections(bg)
	if err != nil {
		t.Fatal(err)
	}
	l := &liveELN{t: t, cfg: liveConfig(t), src: s}
	for _, n := range nodes {
		for _, c := range n.Children {
			if c.Path == "AIExamples/ChemAssistent tests" {
				l.collect = *c.ID
			}
		}
	}
	if l.collect == 0 {
		t.Skip("the collection AIExamples/ChemAssistent tests does not exist")
	}
	l.cli = NewClient(l.cfg.URL, true)
	if err := l.cli.DetectLine(bg); err != nil {
		t.Fatal(err)
	}
	if err := l.cli.Authenticate(bg, l.cfg.User, l.cfg.Password, ""); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *liveELN) send(method, path string, body io.Reader, ctype string) (int, []byte) {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(bg, 60*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, l.cfg.URL+path, body)
	req.Header.Set("Authorization", "Bearer "+l.cli.token)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		l.t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, answer
}

// remove deletes elements of the type the way the web client does (DELETE /api/v1/ui_state).
func (l *liveELN) remove(typ string, ids ...int64) {
	l.t.Helper()
	list := []any{}
	selected := []any{}
	for _, id := range ids {
		list = append(list, id)
		selected = append(selected, map[string]any{"type": typ, "id": id})
	}
	body, _ := json.Marshal(map[string]any{"currentCollection": map[string]any{"id": l.collect}, "options": map[string]any{"deleteSubsamples": false},
		typ: map[string]any{"checkedAll": false, "checkedIds": list}, "selecteds": selected})
	if status, answer := l.send("DELETE", "/api/v1/ui_state", bytes.NewReader(body), "application/json"); status != 200 {
		l.t.Errorf("could not delete %s %v: %d %.100s", typ, ids, status, answer)
	}
}

// create makes a Workflow element named testElementName in the test collection with one
// attached file per entry of files, and returns its id. The element is deleted when the test ends.
func (l *liveELN) create(files map[string][]byte) int64 {
	l.t.Helper()
	// Leftovers of an earlier run that died.
	if page, err := l.src.Page(bg, Collection{ID: &l.collect}, "wrk", 1, 50); err == nil {
		for _, row := range page.Items {
			if row.Name == testElementName {
				l.remove("wrk", row.ID)
			}
		}
	}
	var klass struct {
		Klass map[string]any `json:"klass"`
	}
	if _, err := l.cli.getJSON(bg, "/api/v1/generic_elements/klass.json?name=wrk", nil, "", &klass); err != nil {
		l.t.Skipf("no Workflow class on this instance: %v", err)
	}
	k := klass.Klass
	release := k["properties_release"].(map[string]any)
	var props map[string]any
	copied, _ := json.Marshal(release)
	_ = json.Unmarshal(copied, &props)
	layers, _ := props["layers"].(map[string]any)
	for key, layer := range layers {
		if m, _ := layer.(map[string]any); m["wf"] == true {
			delete(layers, key)
		} else {
			m["ai"] = []any{}
		}
	}
	analyses := map[string]any{"name": "new", "children": []any{}, "attachments": []any{}, "is_deleted": false, "is_new": true, "description": "",
		"extended_metadata": map[string]any{"report": true}, "container_type": "analyses", "id": newUUID()}
	root := map[string]any{"name": "new", "children": []any{analyses}, "attachments": []any{}, "is_deleted": false, "is_new": true, "description": "",
		"extended_metadata": map[string]any{"report": true}, "container_type": "root", "id": newUUID()}
	// The element is saved with the records of its new files (as chemotion_api's add_file does), then the files go up.
	records := []any{}
	uuids := map[string]string{}
	for name, content := range files {
		uid := newUUID()
		uuids[name] = uid
		compact := fmt.Sprintf(`{"file":{"preview":"%s/images/wild_card/not_available.svg"},"name":%q,"filename":%q,"is_deleted":false,`+
			`"_preview":"/images/wild_card/not_available.svg","is_image_field":%v,"filesize":%d,"id":%q,"is_new":true}`,
			l.cfg.URL, name, name, strings.HasSuffix(name, ".png"), len(content), uid)
		sum := sha256.Sum256([]byte(compact))
		var record map[string]any
		_ = json.Unmarshal([]byte(compact), &record)
		record["_checksum"], record["identifier"] = hex.EncodeToString(sum[:]), uid
		records = append(records, record)
	}
	body, _ := json.Marshal(map[string]any{"type": "wrk", "is_new": true, "name": testElementName, "can_copy": true, "klassType": "GenericEl",
		"element_klass": k, "element_klass_id": k["id"], "properties": props, "properties_release": release, "attachments": records, "files": []any{},
		"container": root, "collection_id": l.collect, "short_label": "GOTEST-1", "segments": []any{}})
	status, answer := l.send("POST", "/api/v1/generic_elements", bytes.NewReader(body), "application/json")
	if status != 200 && status != 201 {
		l.t.Skipf("the instance would not create a test element: %d %.100s", status, answer)
	}
	var created struct {
		Element struct {
			ID int64 `json:"id"`
		} `json:"element"`
	}
	if json.Unmarshal(answer, &created) != nil || created.Element.ID == 0 {
		l.t.Fatalf("unexpected answer: %.100s", answer)
	}
	id := created.Element.ID
	l.t.Cleanup(func() { l.remove("wrk", id) })

	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	for name := range files {
		_ = form.WriteField("attfilesIdentifier[]", uuids[name])
	}
	_ = form.WriteField("att_type", "Element")
	_ = form.WriteField("att_id", strconv.FormatInt(id, 10))
	_ = form.WriteField("seInfo", "{}")
	for name, content := range files {
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="attfiles[]"; filename=%q`, name))
		header.Set("Content-Type", "application/octet-stream")
		part, _ := form.CreatePart(header)
		_, _ = part.Write(content)
	}
	_ = form.Close()
	if status, answer := l.send("POST", "/api/v1/generic_elements/upload_generics_files", &buf, form.FormDataContentType()); status != 201 && status != 200 {
		l.t.Fatalf("upload: %d %.100s", status, answer)
	}
	return id
}

// newUUID is a random version 4 UUID (an attachment's identifier must be new on the server).
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func tinyPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		img.Set(x, x, color.RGBA{255, 0, 0, 255})
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

func TestLiveAttachmentPreviewAndDownload(t *testing.T) {
	l := newLiveELN(t)
	csv := []byte("x,y\n1,2\n3,4\n")
	picture := tinyPNG()
	id := l.create(map[string][]byte{"data.csv": csv, "pic.png": picture})

	// The listing finds it, the details carry its attachments.
	page, err := l.src.Page(bg, Collection{ID: &l.collect}, "wrk", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range page.Items {
		found = found || row.ID == id
	}
	if !found {
		t.Fatalf("element %d not in the listing of the test collection", id)
	}
	raw, err := l.src.DetailsRaw(bg, "wrk", id, strconv.FormatInt(l.collect, 10))
	if err != nil {
		t.Fatal(err)
	}
	attachments := map[string]int64{}
	list, _ := raw.Data["attachments"].([]any)
	if list == nil {
		list, _ = raw.Attachments.([]any)
	}
	for _, a := range list {
		m, _ := a.(map[string]any)
		name, _ := m["filename"].(string)
		aid, _ := anyInt64(m["id"])
		attachments[name] = aid
	}
	if attachments["data.csv"] == 0 || attachments["pic.png"] == 0 {
		t.Fatalf("attachments %v (raw attachments %T)", attachments, raw.Attachments)
	}

	// Download: the content arrives, a limit below the size writes nothing.
	dir := t.TempDir()
	target := filepath.Join(dir, "out", "nested", "data.csv")
	got, err := l.src.Download(bg, attachments["data.csv"], target, 50_000_000)
	if err != nil || got.Size != int64(len(csv)) {
		t.Fatalf("%v %+v", err, got)
	}
	if data, _ := os.ReadFile(target); !bytes.Equal(data, csv) {
		t.Fatalf("content %q", data)
	}
	refused := filepath.Join(dir, "refused.csv")
	_, err = l.src.Download(bg, attachments["data.csv"], refused, 5)
	wantError(t, err, "limit of 5 B")
	if entries, _ := filepath.Glob(filepath.Join(dir, "refused*")); len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "out", "nested", ".*")); len(left) != 0 {
		t.Fatalf("partial file left: %v", left)
	}
	_, err = l.src.Download(bg, 999_999_999, filepath.Join(dir, "none"), NoLimit)
	wantError(t, err, "Chemotion answered") // a file that is not there: 401 or 404

	// Preview: the picture comes back (the thumbnail or the image route), a CSV has none.
	img, err := l.src.Preview(bg, PreviewAttachment, attachments["pic.png"])
	if err != nil || img == nil || img.Mime != "image/png" || img.Encoding != "base64" {
		t.Fatalf("%v %+v", err, img)
	}
	if img, err := l.src.Preview(bg, PreviewAttachment, attachments["data.csv"]); err != nil || img != nil {
		t.Fatalf("a CSV has no preview: %v %+v", err, img)
	}
	l.src.RememberPreviews(map[int64]int64{4242: attachments["pic.png"]})
	if img, err := l.src.Preview(bg, PreviewAnalysis, 4242); err != nil || img == nil {
		t.Fatalf("%v %+v", err, img)
	}
}
