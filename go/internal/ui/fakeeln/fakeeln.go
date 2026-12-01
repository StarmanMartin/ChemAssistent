// Package fakeeln is a scripted ELN for the widget tests and the binary's -shot mode: a collection tree,
// element listings, detail view models built from the recorded fixtures of internal/views (a sample with
// analyses, a reaction whose table rows link to samples), previews and downloads. It implements
// uilogic.Source and does not import gotk3.
package fakeeln

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// Host is the fake ELN's address in the links.
const Host = "http://eln.test"

func i64(n int64) *int64 { return &n }

// Fake is the scripted ELN. Fields may be changed by a test before the panels start (not while requests run).
type Fake struct {
	mu sync.Mutex
	// Calls records "types", "collections", "page <collection> <type> <n>", "details <type> <id>", "preview <kind> <id>",
	// "download <id>".
	Calls []string
	// Delay makes every request wait.
	Delay time.Duration
	// Err answers a method's requests ("types", "collections", "page", "details", "preview", "download") with it.
	Err map[string]error
	// ErrOnce answers the next request of a method with the error, then goes on normally.
	ErrOnce map[string]error
	// Shown is the set of shown types (default sample, reaction, research_plan, wellplate, screen).
	Shown map[string]bool
	// Samples is the number of samples in the collection "Main Test" (default 12: two pages).
	Samples int
	// SavedTypes are the arguments of SaveTypes calls.
	SavedTypes [][]string
	// Downloaded are the attachment ids written.
	Downloaded []int64

	fixtures string
}

// New makes the fake; fixtures are read from internal/views' recorded files.
func New() *Fake {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "compat", "views", "fixtures")
	return &Fake{Err: map[string]error{}, ErrOnce: map[string]error{}, Samples: 12, fixtures: root,
		Shown: map[string]bool{"sample": true, "reaction": true, "research_plan": true, "wellplate": true, "screen": true}}
}

func (f *Fake) enter(method, call string) error {
	f.mu.Lock()
	f.Calls = append(f.Calls, call)
	delay := f.Delay
	err := f.Err[method]
	if once := f.ErrOnce[method]; once != nil {
		err = once
		delete(f.ErrOnce, method)
	}
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	return err
}

// SavedTypesList is a copy of SavedTypes.
func (f *Fake) SavedTypesList() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.SavedTypes...)
}

// CallList is a copy of Calls.
func (f *Fake) CallList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// Count is how many calls start with prefix.
func (f *Fake) Count(prefix string) int {
	n := 0
	for _, c := range f.CallList() {
		if len(c) >= len(prefix) && c[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

// Collections: All, Main Test (with Sub), Reactions, and "Shared with me" with one shared collection.
func (f *Fake) Collections(context.Context) ([]*eln.Node, error) {
	if err := f.enter("collections", "collections"); err != nil {
		return nil, err
	}
	url := func(id int64) string { return fmt.Sprintf("%s/mydb/collection/%d", Host, id) }
	main := &eln.Node{ID: i64(2), Label: "Main Test", Path: "Main Test", URL: url(2)}
	main.Children = []*eln.Node{{ID: i64(3), Label: "Sub", Path: "Main Test/Sub", URL: url(3)}}
	return []*eln.Node{
		{ID: i64(1), Label: "All", Path: "All", URL: url(1)},
		main,
		{ID: i64(4), Label: "Reactions", Path: "Reactions", URL: url(4)},
		{Label: "Shared with me", Path: "Shared with me", Shared: true, Children: []*eln.Node{
			{ID: i64(7), Label: "From Ann", Path: "Shared with me/From Ann", Shared: true, URL: Host + "/mydb/scollection/7"}}},
	}, nil
}

// Types: sample, reaction, wellplate, screen, research plan, cell line and a generic "Try".
func (f *Fake) Types(context.Context) ([]eln.TypeInfo, error) {
	if err := f.enter("types", "types"); err != nil {
		return nil, err
	}
	all := []eln.TypeInfo{{Name: "sample", Label: "Sample"}, {Name: "reaction", Label: "Reaction"},
		{Name: "wellplate", Label: "Wellplate"}, {Name: "screen", Label: "Screen"},
		{Name: "research_plan", Label: "Research plan"}, {Name: "cell_line", Label: "Cell line"},
		{Name: "try", Label: "Try", Generic: true}}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range all {
		all[i].Shown = f.Shown[all[i].Name]
	}
	return all, nil
}

// SaveTypes records the choice.
func (f *Fake) SaveTypes(shown, known []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.SavedTypes = append(f.SavedTypes, append([]string(nil), shown...))
	return nil
}

func sampleRow(n int64, short, name string, collection int64) eln.Row {
	return eln.Row{ID: n, Type: "sample", ShortLabel: short, Name: name, UpdatedAt: "2026-11-0" + strconv.Itoa(int(n%9)+1),
		URL:     fmt.Sprintf("%s/mydb/collection/%d/sample/%d", Host, collection, n),
		Tooltip: "Sample " + short + "\n" + name + "\nid " + strconv.FormatInt(n, 10)}
}

// Page lists Samples samples (ids 325, 846 and 1001…) and two reactions in "Main Test", one reaction in
// "Reactions", nothing elsewhere; PerPage rows per page.
func (f *Fake) Page(_ context.Context, c eln.Collection, typeName string, page, perPage int) (*eln.PageResult, error) {
	cid := int64(0)
	if c.ID != nil {
		cid = *c.ID
	}
	if err := f.enter("page", fmt.Sprintf("page %d %s %d", cid, typeName, page)); err != nil {
		return nil, err
	}
	var rows []eln.Row
	switch {
	case cid == 2 && typeName == "sample":
		f.mu.Lock()
		n := f.Samples
		f.mu.Unlock()
		base := []eln.Row{sampleRow(325, "TST-1", "Benzoic acid test", 2), sampleRow(846, "API-751", "Ana", 2)}
		for i := int64(0); i < int64(n); i++ {
			if int(i) < len(base) {
				rows = append(rows, base[i])
			} else {
				rows = append(rows, sampleRow(1000+i, fmt.Sprintf("TST-%d", i), fmt.Sprintf("Sample number %d", i), 2))
			}
		}
	case (cid == 2 || cid == 4) && typeName == "reaction":
		rows = []eln.Row{{ID: 51, Type: "reaction", ShortLabel: "API-R51", Name: "Esterification M7", UpdatedAt: "2026-11-10",
			URL: fmt.Sprintf("%s/mydb/collection/%d/reaction/51", Host, cid), Tooltip: "Reaction API-R51\nEsterification M7\nid 51"}}
	}
	start := (page - 1) * perPage
	end := min(start+perPage, len(rows))
	res := &eln.PageResult{Items: []eln.Row{}, Total: len(rows), Page: page, More: end < len(rows)}
	if start < len(rows) {
		res.Items = rows[start:end]
	}
	return res, nil
}

func (f *Fake) load(name string) map[string]any {
	raw, err := os.ReadFile(filepath.Join(f.fixtures, name))
	if err != nil {
		panic(err)
	}
	data, err := views.ParseJSON(raw)
	if err != nil {
		panic(err)
	}
	return data
}

// MoleculeSVG is a hand-drawn structure (a benzene ring with a carboxyl group) for the sample's image.
const MoleculeSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="260" height="170" viewBox="0 0 260 170">` +
	`<rect width="260" height="170" fill="white"/><g stroke="black" stroke-width="2" fill="none">` +
	`<polygon points="70,40 105,60 105,100 70,120 35,100 35,60"/><line x1="105" y1="60" x2="140" y2="40"/>` +
	`<line x1="140" y1="40" x2="175" y2="60"/><line x1="140" y1="40" x2="140" y2="8"/></g>` +
	`<text x="178" y="68" font-size="18" fill="red" font-family="sans-serif">OH</text>` +
	`<text x="132" y="6" font-size="18" fill="red" font-family="sans-serif">O</text></svg>`

// Details builds the view model of a recorded element: sample 846 carries the analyses fixture, every other
// sample the plain one (id and labels changed), reaction 51 the reaction fixture whose rows link to samples.
func (f *Fake) Details(_ context.Context, typeName string, id int64, collectionID string) (views.Model, error) {
	if err := f.enter("details", fmt.Sprintf("details %s %d", typeName, id)); err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/mydb/collection/%s/%s/%d", Host, collectionID, typeName, id)
	switch typeName {
	case "sample":
		data := f.load("sample_v401.json")
		data["id"] = id
		switch id {
		case 846:
			data["container"] = f.load("analyses_sample_v401.json")["container"]
			data["short_label"], data["name"] = "API-751", "Ana"
		case 325:
		default:
			data["short_label"], data["name"] = fmt.Sprintf("TST-%d", id-1000), fmt.Sprintf("Sample number %d", id-1000)
		}
		return views.View("sample", data, map[string]views.Image{"image": views.SVG(MoleculeSVG)}, url), nil
	case "reaction":
		return views.View("reaction", f.load("reaction_v401.json"), map[string]views.Image{"scheme": views.SVG(MoleculeSVG)}, url), nil
	}
	return views.Stub(typeName, map[string]any{"id": id}), nil
}

// previewPNG is a small spectrum-like chart.
func previewPNG() string {
	img := image.NewRGBA(image.Rect(0, 0, 320, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{245, 245, 245, 255})
		}
	}
	for x := 0; x < 320; x++ {
		peak := 0
		for _, c := range []int{60, 130, 135, 220, 275} {
			d := x - c
			peak += int(90 * 1 / (1 + float64(d*d)/9))
		}
		for y := 119; y > 119-min(peak, 110); y-- {
			img.Set(x, y, color.RGBA{30, 90, 170, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// Preview gives a small PNG for every attachment and analysis.
func (f *Fake) Preview(_ context.Context, kind string, id int64) (*eln.Image, error) {
	if err := f.enter("preview", fmt.Sprintf("preview %s %d", kind, id)); err != nil {
		return nil, err
	}
	return &eln.Image{Mime: "image/png", Data: previewPNG(), Encoding: "base64"}, nil
}

// Download writes a few bytes to target.
func (f *Fake) Download(_ context.Context, id int64, target string, maxBytes int64) (*eln.DownloadResult, error) {
	if err := f.enter("download", fmt.Sprintf("download %d", id)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	body := []byte("fake attachment " + strconv.FormatInt(id, 10) + "\n")
	if err := os.WriteFile(target, body, 0o600); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.Downloaded = append(f.Downloaded, id)
	f.mu.Unlock()
	return &eln.DownloadResult{Path: target, Size: int64(len(body))}, nil
}
