package resultview

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

type fixtureEvent struct {
	Kind    string     `json:"kind"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	URLs    []string   `json:"urls"`
	Text    string     `json:"text"`
}

type fixture struct {
	Results []struct {
		Doc    string         `json:"doc"`
		Events []fixtureEvent `json:"events"`
		Copy   string         `json:"copy"`
		Cells  []string       `json:"cells"`
	} `json:"results"`
	Clips []struct {
		Text  string `json:"text"`
		Limit int    `json:"limit"`
		Want  string `json:"want"`
	} `json:"clips"`
	Constants struct {
		Columns  int      `json:"MAX_TABLE_COLUMNS"`
		Cell     int      `json:"MAX_CELL_CHARS"`
		Image    int      `json:"MAX_IMAGE_WIDTH"`
		Tabs     int      `json:"MAX_RESULT_TABS"`
		Sections []string `json:"LINK_SECTIONS"`
	} `json:"constants"`
}

func load(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/compat/results/results.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// What app.py's result_widget, "Copy JSON" and cell_text make of 31 documents (recorded by
// testdata/compat/make_results.py) is what Build, Dumps and CellText make.
func TestEqualToPython(t *testing.T) {
	f := load(t)
	for _, c := range f.Results {
		v, err := Parse([]byte(c.Doc))
		if err != nil {
			t.Fatalf("%s: %v", c.Doc, err)
		}
		var got []fixtureEvent
		for _, e := range Build(v).Flatten() {
			got = append(got, fixtureEvent{Kind: e.Kind, Columns: e.Columns, Rows: e.Rows, URLs: e.URLs, Text: e.Text})
		}
		if !reflect.DeepEqual(norm(got), norm(c.Events)) {
			t.Errorf("%s\n got  %+v\n want %+v", c.Doc, got, c.Events)
		}
		if copyText := Dumps(v, 2); copyText != c.Copy {
			t.Errorf("%s: copy\n got  %q\n want %q", c.Doc, copyText, c.Copy)
		}
		want := c.Cells
		items := v.Items
		gotCells := []string{CellText(v)}
		for _, item := range items {
			gotCells = append(gotCells, CellText(item))
		}
		if !reflect.DeepEqual(gotCells, want) {
			t.Errorf("%s: cells\n got  %q\n want %q", c.Doc, gotCells, want)
		}
	}
}

// norm makes nil and empty slices equal.
func norm(events []fixtureEvent) []fixtureEvent {
	out := make([]fixtureEvent, len(events))
	for i, e := range events {
		if e.Columns == nil {
			e.Columns = []string{}
		}
		if e.Rows == nil {
			e.Rows = [][]string{}
		}
		if e.URLs == nil {
			e.URLs = []string{}
		}
		out[i] = e
	}
	return out
}

func TestClipAndConstants(t *testing.T) {
	f := load(t)
	for _, c := range f.Clips {
		if got := Clip(c.Text, c.Limit); got != c.Want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.Text, c.Limit, got, c.Want)
		}
	}
	if f.Constants.Columns != MaxTableColumns || f.Constants.Cell != MaxCellChars || f.Constants.Image != MaxImageWidth {
		t.Errorf("constants differ: %+v", f.Constants)
	}
	// G13 added "Conversation" in front of the Python app's sections.
	if !reflect.DeepEqual(append([]string{"Conversation"}, f.Constants.Sections...), app.LinkSections) {
		t.Errorf("app constants differ: %+v", f.Constants)
	}
}

func TestSingleElementIsAClickableRow(t *testing.T) {
	v, _ := Parse([]byte(`{"url": "http://x", "name": "N", "id": 3}`))
	b := Build(v)
	if b.Kind != KindTable || !b.HasURLs || b.URLs[0] != "http://x" || !reflect.DeepEqual(b.Columns, []string{"name", "id"}) {
		t.Fatalf("%+v", b)
	}
}

func TestColumnsAreCapped(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`[{`)
	for i := 0; i < 20; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`"k` + string(rune('a'+i)) + `":1`)
	}
	sb.WriteString(`}]`)
	v, _ := Parse([]byte(sb.String()))
	if n := len(Build(v).Columns); n != MaxTableColumns {
		t.Fatalf("%d columns", n)
	}
}

func TestLongTextIsClipped(t *testing.T) {
	v := Text(strings.Repeat("é", MaxTextChars+5))
	b := Build(v)
	if !strings.HasSuffix(b.Text, "\n... (5 more characters not shown)") || len([]rune(b.Text)) != MaxTextChars+len([]rune("\n... (5 more characters not shown)")) {
		t.Fatalf("%d runes", len([]rune(b.Text)))
	}
}

func TestPythonFloats(t *testing.T) {
	for in, want := range map[string]string{"1.0": "1.0", "1e5": "100000.0", "1e16": "1e+16", "1.5e-7": "1.5e-07", "0.0001": "0.0001",
		"0.00001": "1e-05", "123456789.125": "123456789.125", "-2.50": "-2.5", "1E400": "Infinity"} {
		v := number(in)
		if v.Num != want {
			t.Errorf("%s -> %s, want %s", in, v.Num, want)
		}
	}
	if v := number("-0"); v.Num != "0" {
		t.Errorf("-0 -> %s", v.Num)
	}
}

func TestBuildPage(t *testing.T) {
	// Chemotion: stdout, result as a table, files and a link.
	p := BuildPage(&app.CardResult{OK: true, Stdout: "hi  \n\n", Result: json.RawMessage(`[{"id": 1, "url": "u"}]`),
		ExchangedFiles: []string{"/tmp/ex/a.png"}, NotebookURL: "http://nb", Notes: []string{"note"}})
	if p.Stdout != "hi" || p.Result == nil || p.Result.Kind != KindTable || len(p.Files) != 1 || p.Files[0].Name != "a.png" ||
		p.Files[0].URI != "file:///tmp/ex/a.png" || p.NotebookURL != "http://nb" || p.Empty() {
		t.Fatalf("%+v", p)
	}
	// Failed: error only, no result.
	p = BuildPage(&app.CardResult{OK: false, Error: "Boom\n", Result: json.RawMessage(`1`)})
	if p.Error != "Boom" || p.Result != nil {
		t.Fatalf("%+v", p)
	}
	// Blank output and null result: nothing to show.
	p = BuildPage(&app.CardResult{OK: true, Stdout: " \n", Result: json.RawMessage(`null`)})
	if !p.Empty() {
		t.Fatalf("%+v", p)
	}
	// JupyterLab: the last expression is text; copy JSON quotes it.
	p = BuildPage(&app.CardResult{OK: true, Value: "42", HasValue: true})
	if p.Result == nil || p.Result.Kind != KindText || p.Result.Text != "42" || p.ResultJSON != `"42"` {
		t.Fatalf("%+v", p)
	}
	// A job.
	p = BuildPage(&app.CardResult{OK: true, Job: "j1"})
	if !strings.HasPrefix(p.JobNote, "Background job j1 started.") || p.Empty() {
		t.Fatalf("%+v", p)
	}
}

func TestScaledSizeAndDecode(t *testing.T) {
	if w, h := ScaledSize(1440, 901); w != 720 || h != 450 { // 450.5 rounds to even
		t.Errorf("%d x %d", w, h)
	}
	if w, h := ScaledSize(700, 300); w != 700 || h != 300 {
		t.Errorf("%d x %d", w, h)
	}
	if b, err := DecodeImage("aGk"); err != nil || string(b) != "hi" {
		t.Errorf("%q %v", b, err)
	}
}

func TestTabsAndLinks(t *testing.T) {
	if TabTitle(2, "") != "#2 Code" || TabTitle(3, "Find") != "#3 Find" {
		t.Error("TabTitle")
	}
	if Closable(app.StateWaiting) || Closable(app.StateRunning) || !Closable(app.StateDone) || !Closable(app.StateFailed) {
		t.Error("Closable")
	}
	if Counter(0) != "" || Counter(2) != "· 2 waiting for confirmation" {
		t.Error("Counter")
	}
	var l Links
	if !l.Add(app.Link{Section: "Chemotion", URL: "u1"}) || l.Add(app.Link{Section: "Chemotion", URL: "u1"}) ||
		l.Add(app.Link{Section: "Nope", URL: "u2"}) || l.Add(app.Link{Section: "JupyterLab"}) || l.Count() != 1 {
		t.Error("Links")
	}
	if LinksLabel(0) != "Links" || LinksLabel(3) != "Links (3)" {
		t.Error("LinksLabel")
	}
}
