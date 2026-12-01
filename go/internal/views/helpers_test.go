package views

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixturesDir = "../../testdata/compat/views/fixtures"

// load reads a fixture of ELN JSON (order and int/float kept).
func load(t testing.TB, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixturesDir, name))
	if err != nil {
		t.Fatal(err)
	}
	data, err := ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// parse decodes inline JSON.
func parse(t testing.TB, text string) map[string]any {
	t.Helper()
	data, err := ParseJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// with is a shallow copy of data with the pairs set (Python's dict(data, k=v)).
func with(data map[string]any, pairs ...any) map[string]any {
	out := make(map[string]any, len(data)+len(pairs)/2)
	for k, v := range data {
		out[k] = v
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		out[pairs[i].(string)] = pairs[i+1]
	}
	return out
}

// clone is a deep copy that keeps the key order.
func clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if k == OrderKey {
				out[k] = append([]string{}, item.([]string)...)
			} else {
				out[k] = clone(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = clone(item)
		}
		return out
	}
	return v
}

func cloneMap(m map[string]any) map[string]any { return clone(m).(map[string]any) }

// jsonOf is the generic JSON value of a model or section.
func jsonOf(t testing.TB, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func jsonEq(t testing.TB, got any, want string) {
	t.Helper()
	var expected any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("bad expectation %s: %v", want, err)
	}
	if g := jsonOf(t, got); !reflect.DeepEqual(g, expected) {
		gotJSON, _ := json.Marshal(g)
		t.Fatalf("got  %s\nwant %s", gotJSON, want)
	}
}

func eq[T comparable](t testing.TB, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func deepEq(t testing.TB, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(jsonOf(t, got), jsonOf(t, want)) {
		t.Fatalf("got %s\nwant %s", mustJSON(got), mustJSON(want))
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func sectionsOfModel(m Model) []Section { return m["sections"].([]Section) }

// section is the section of that title.
func section(t testing.TB, m Model, title string) Section {
	t.Helper()
	for _, s := range sectionsOfModel(m) {
		if s["title"] == title {
			return s
		}
	}
	t.Fatalf("no section %q in %v", title, titles(m))
	return nil
}

func hasSection(m Model, title string) bool {
	for _, s := range sectionsOfModel(m) {
		if s["title"] == title {
			return true
		}
	}
	return false
}

func titles(m Model) []string {
	out := []string{}
	for _, s := range sectionsOfModel(m) {
		out = append(out, s["title"].(string))
	}
	return out
}

func kinds(m Model) []string {
	out := []string{}
	for _, s := range sectionsOfModel(m) {
		out = append(out, s["kind"].(string))
	}
	return out
}

// rows are the (value, unit) of a fields section by label.
func rows(t testing.TB, m Model, title string) map[string][2]string {
	t.Helper()
	out := map[string][2]string{}
	for _, r := range section(t, m, title)["rows"].([]map[string]any) {
		out[r["label"].(string)] = [2]string{r["value"].(string), r["unit"].(string)}
	}
	return out
}

func labels(t testing.TB, m Model, title string) []string {
	t.Helper()
	out := []string{}
	for _, r := range section(t, m, title)["rows"].([]map[string]any) {
		out = append(out, r["label"].(string))
	}
	return out
}

func tableRows(t testing.TB, m Model, title string) [][]string {
	t.Helper()
	return section(t, m, title)["rows"].([][]string)
}

func tableColumns(s Section) []string { return s["columns"].([]string) }

func notes(m Model) []string { return m["notes"].([]string) }

func equalStrings(t testing.TB, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(append([]string{}, got...), append([]string{}, want...)) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func contains(list []string, part string) bool {
	for _, item := range list {
		if strings.Contains(item, part) {
			return true
		}
	}
	return false
}

func equalRows(t testing.TB, got [][]string, want ...[]string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows got %q\nwant %q", got, want)
	}
}

var scheme = Image{Mime: "image/svg+xml", Data: "<svg>scheme</svg>"}

func view(t testing.TB, typ string, data map[string]any, images map[string]Image, url string) Model {
	t.Helper()
	return View(typ, data, images, url)
}
