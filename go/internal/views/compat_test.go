package views

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The cases of testdata/compat/views/cases.json were made by
// testdata/compat/make_views.py: Python's element_views / element_types /
// element_generic on every fixture, on the variants the Python tests build and
// on random mutations. Go must give the same JSON (all strings byte for byte).

func casesPath() string {
	if path := os.Getenv("VIEWS_CASES"); path != "" {
		return path
	}
	return "../../testdata/compat/views/cases.json.gz"
}

// readCases reads the cases, gunzipping a .gz file (the committed one is gzipped: 84 kB instead of 2.8 MB).
func readCases(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(path, ".gz") {
		return raw, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

type compatCase struct {
	Name   string `json:"name"`
	Fn     string `json:"fn"`
	Expect any    `json:"expect"`
	Error  bool   `json:"error"`
}

func loadCases(t *testing.T) ([]compatCase, []map[string]any) {
	t.Helper()
	raw, err := readCases(casesPath())
	if err != nil {
		t.Fatal(err)
	}
	var plain struct {
		Cases []compatCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	ordered, err := ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	var args []map[string]any
	for _, c := range list(ordered["cases"]) {
		args = append(args, dict(dict(c)["args"]))
	}
	if len(args) != len(plain.Cases) {
		t.Fatalf("cases: %d vs %d", len(args), len(plain.Cases))
	}
	return plain.Cases, args
}

// expandFill makes the big images the cases file only describes ({"$fill": n, ...}).
func expandFill(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if size, ok := x["$fill"]; ok {
			n, _ := intValue(size)
			image := map[string]any{"mime": x["mime"], "data": str(x["prefix"]) + strings.Repeat("x", int(n)) + str(x["suffix"])}
			if enc, has := x["encoding"]; has {
				image["encoding"] = enc
			}
			return image
		}
		out := map[string]any{}
		for key, item := range x {
			out[key] = expandFill(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = expandFill(item)
		}
		return out
	}
	return v
}

func toImage(v any) *Image {
	switch x := v.(type) {
	case string:
		image := SVG(x)
		return &image
	case map[string]any:
		return &Image{Mime: str(x["mime"]), Data: str(x["data"]), Encoding: strOr(x["encoding"])}
	}
	return nil
}

func toImages(v any) map[string]Image {
	images := map[string]Image{}
	for key, item := range dict(v) {
		if key == OrderKey {
			continue
		}
		if image := toImage(item); image != nil {
			images[key] = *image
		}
	}
	return images
}

// runCase calls the function a case names.
func runCase(fn string, args map[string]any) (any, error) {
	args = dict(expandFill(args))
	url := ""
	if args["url"] != nil {
		url = str(args["url"])
	}
	data := dict(args["data"])
	switch fn {
	case "view":
		return View(str(args["type"]), data, toImages(args["images"]), url), nil
	case "adapter":
		model, ok := RawAdapter(str(args["type"]), data, toImages(args["images"]), url)
		if !ok {
			return nil, fmt.Errorf("no adapter %v", args["type"])
		}
		return model, nil
	case "sample_view":
		return SampleView(data, toImage(args["image"]), url), nil
	case "generic_view":
		return GenericView(data, nil, url, dict(args["klass"])), nil
	case "image_refs":
		return ImageRefs(str(args["type"]), data), nil
	case "segments":
		return SegmentSections(data), nil
	case "analyses":
		return AnalysesSection(data), nil
	case "preview":
		if id, ok := AnalysisPreviewAttachment(dict(args["analysis"])); ok {
			return id, nil
		}
		return nil, nil
	case "fmt_number":
		digits, _ := intValue(args["digits"])
		return FmtNumber(args["value"], int(digits)), nil
	case "delta_text":
		return DeltaText(args["value"]), nil
	case "delta_markup":
		return DeltaMarkup(args["value"]), nil
	case "formula":
		return FormulaValue(dict(args["field"]), dict(args["layer"])), nil
	case "text_formula":
		return TextFormulaValue(dict(args["field"]), dict(args["layers"])), nil
	case "show_properties":
		shown, label := ShowProperties(dict(args["item"]), dict(args["layers"]))
		return []any{shown, label}, nil
	case "unit_label":
		return UnitLabel(args["system"], args["key"]), nil
	case "range":
		return rangeText(data, str(args["field"])), nil
	case "row_label":
		index, _ := intValue(args["index"])
		return RowLabel(int(index)), nil
	case "well_position":
		return WellPosition(dict(args["well"])), nil
	}
	return nil, fmt.Errorf("unknown fn %q", fn)
}

func safeRun(fn string, args map[string]any) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return runCase(fn, args)
}

// canonical turns a Go result into the generic JSON value (float64 numbers) the expectation has.
func canonical(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func diffPath(a, b any, path string) string {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return path + ": type"
		}
		for key := range x {
			if _, has := y[key]; !has {
				return path + "." + key + ": missing in expected"
			}
			if d := diffPath(x[key], y[key], path+"."+key); d != "" {
				return d
			}
		}
		for key := range y {
			if _, has := x[key]; !has {
				return path + "." + key + ": missing in Go"
			}
		}
		return ""
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return fmt.Sprintf("%s: list %d vs %d", path, len(x), len(y))
		}
		for i := range x {
			if d := diffPath(x[i], y[i], fmt.Sprintf("%s[%d]", path, i)); d != "" {
				return d
			}
		}
		return ""
	}
	if !reflect.DeepEqual(a, b) {
		return fmt.Sprintf("%s: go %q expected %q", path, fmt.Sprint(a), fmt.Sprint(b))
	}
	return ""
}

func TestCompatCases(t *testing.T) {
	cases, args := loadCases(t)
	failed := 0
	for i, c := range cases {
		result, err := safeRun(c.Fn, args[i])
		if c.Error {
			if err != nil && strings.HasPrefix(err.Error(), "panic") {
				t.Errorf("%s: panic where Python raised: %v", c.Name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			failed++
			continue
		}
		got := canonical(t, result)
		if d := diffPath(got, c.Expect, ""); d != "" {
			failed++
			if failed <= 25 {
				t.Errorf("%s (%s): %s", c.Name, c.Fn, d)
			}
		}
	}
	t.Logf("%d cases, %d different", len(cases), failed)
}

// The same data decoded with encoding/json (float64, no key order) must not panic; a
// difference is allowed only where key order matters.
func TestCompatPlainDecoding(t *testing.T) {
	raw, err := readCases(casesPath())
	if err != nil {
		t.Fatal(err)
	}
	var plain struct {
		Cases []struct {
			Name   string         `json:"name"`
			Fn     string         `json:"fn"`
			Args   map[string]any `json:"args"`
			Expect any            `json:"expect"`
			Error  bool           `json:"error"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	different := 0
	for _, c := range plain.Cases {
		result, err := safeRun(c.Fn, c.Args)
		if err != nil && strings.HasPrefix(err.Error(), "panic") {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		if err != nil || c.Error {
			continue
		}
		if diffPath(canonical(t, result), c.Expect, "") != "" {
			different++
		}
	}
	t.Logf("%d of %d cases differ with plain float64 decoding (key order / int-float)", different, len(plain.Cases))
}

func TestParseJSONKeepsOrderAndNumbers(t *testing.T) {
	data, err := ParseJSON([]byte(`{"b": 1, "a": {"z": 1.0, "y": [1, {"k": null}]}, "b2": "x", "b": 2}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(data); !reflect.DeepEqual(got, []string{"b", "a", "b2"}) {
		t.Fatalf("keys %v", got)
	}
	if got := keysOf(dict(data["a"])); !reflect.DeepEqual(got, []string{"z", "y"}) {
		t.Fatalf("inner keys %v", got)
	}
	if n, ok := data["b"].(json.Number); !ok || n.String() != "2" || !isPyInt(n) {
		t.Fatalf("b = %#v", data["b"])
	}
	if z := dict(data["a"])["z"]; isPyInt(z) {
		t.Fatalf("1.0 is a float: %#v", z)
	}
	if _, err := ParseJSON([]byte(`[1]`)); err == nil {
		t.Fatal("an array is no object")
	}
	if _, err := ParseJSON([]byte(`{"a": 1} x`)); err == nil {
		t.Fatal("extra data")
	}
	// plain data without OrderKey: sorted keys
	if got := keysOf(map[string]any{"b": 1, "a": 2}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("sorted keys %v", got)
	}
}
