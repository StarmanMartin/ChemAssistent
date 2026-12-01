package training

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

var compatRaw = map[string]bool{"junk": true, "old": true, "weird": true}

var compatVariants = map[string]Options{
	"default":  {Private: map[string]string{"url": "https://eln.kit.edu", "user": "martin"}, Redact: []string{"tok-123456", "ab"}},
	"recovery": {Recovery: true, IncludeReasoning: true},
	"split":    {Split: &[3]float64{0.5, 0.25, 0.25}},
}

func compatOptions(o Options) Options {
	o.Checker = StubChecker{Reject: []string{"def (:", "x = = 1"}}
	o.Dirs = Dirs{State: "/fx/state", Workspace: "/fx/app/workspace", Skills: "/fx/app/skills", Home: "/fx/home"}
	o.Today = func() string { return "2026-01-01" }
	return o
}

func fixtureRecords(t *testing.T) []string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "compat", "training", "records", "*.json"))
	if len(matches) < 20 {
		t.Fatal("no compat fixtures (go/testdata/compat/training/records)")
	}
	return matches
}

func writeSummary(t *testing.T, dir string, s *ExportSummary) {
	t.Helper()
	raw, _ := json.MarshalIndent(map[string]any{"conversations": s.Conversations, "used": s.Used, "skipped": s.Skipped,
		"sft": s.SFT, "preference": s.Preference, "kto": s.KTO, "replacements": s.Replacements,
		"redacted": s.Redacted, "text": s.Text()}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonValue(t *testing.T, path string) any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func sameExport(t *testing.T, got, want, what string) {
	t.Helper()
	for _, name := range []string{"sft", "preference", "kto", "meta"} {
		a, b := readRows(t, filepath.Join(got, name+".jsonl")), readRows(t, filepath.Join(want, name+".jsonl"))
		if len(a) != len(b) {
			t.Errorf("%s %s: %d rows, want %d", what, name, len(a), len(b))
			continue
		}
		for i := range a {
			if !reflect.DeepEqual(a[i], b[i]) {
				x, _ := json.Marshal(a[i])
				y, _ := json.Marshal(b[i])
				t.Errorf("%s %s row %d differs:\n got %.600s\nwant %.600s", what, name, i, x, y)
				break
			}
		}
	}
	ra, _ := os.ReadFile(filepath.Join(got, "README.md"))
	rb, _ := os.ReadFile(filepath.Join(want, "README.md"))
	if string(ra) != string(rb) {
		t.Errorf("%s README differs:\n%s\n---\n%s", what, ra, rb)
	}
	if !reflect.DeepEqual(jsonValue(t, filepath.Join(got, "summary.json")), jsonValue(t, filepath.Join(want, "summary.json"))) {
		t.Errorf("%s summary: %v vs %v", what, jsonValue(t, filepath.Join(got, "summary.json")), jsonValue(t, filepath.Join(want, "summary.json")))
	}
}

// TestCompatExportOfPythonRecords: the records Python wrote export to the same samples in Go as in Python.
func TestCompatExportOfPythonRecords(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(trainingDir(), 0o700)
	for _, file := range fixtureRecords(t) {
		raw, _ := os.ReadFile(file)
		if err := os.WriteFile(filepath.Join(trainingDir(), filepath.Base(file)), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, o := range compatVariants {
		out := filepath.Join(t.TempDir(), name)
		summary, err := Export(out, compatOptions(o))
		if err != nil {
			t.Fatal(err)
		}
		writeSummary(t, out, summary)
		sameExport(t, out, filepath.Join("..", "..", "testdata", "compat", "training", "expected", name), name)
	}
}

// TestCompatLoadPythonRecords: what Python's record() wrote is read to the same values.
func TestCompatLoadPythonRecords(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(trainingDir(), 0o700)
	for _, file := range fixtureRecords(t) {
		raw, _ := os.ReadFile(file)
		_ = os.WriteFile(filepath.Join(trainingDir(), filepath.Base(file)), raw, 0o600)
	}
	d := Load("edited")
	if d == nil || d.Version != 1 || d.ID != "edited" || d.Created <= 0 || len(d.Turns) != 1 || d.Turns[0].Outcome != "done" {
		t.Fatalf("%+v", d)
	}
	e := d.Events["t1"]
	if e == nil || e.Decision != "edited" || e.OriginalCode != "print(1)" || e.ExecutedCode != "print(2)" ||
		e.OK == nil || !*e.OK || e.DurationS == nil || *e.DurationS != 0.5 || e.Tool != "execute_python" {
		t.Errorf("%+v", e)
	}
	if r := Load("ratings"); r == nil || !reflect.DeepEqual(r.Ratings, map[int]int{2: 1, 4: -1, 6: 1}) {
		t.Errorf("%+v", r)
	}
	if Load("junk") != nil {
		t.Error("junk")
	}
	if d.Meta["agent"] != "api" || len(d.Messages) != 5 {
		t.Errorf("%v", d.Meta)
	}
}

// TestCompatWrite writes what Python's `make_training.py --check <dir>` verifies. It runs only with
// CHEMASSISTENT_COMPAT_OUT=<dir> (and never starts Python): every record is read with Load and
// written again with Record, the unreadable files are copied as they are, and the exports of every
// option set are written next to them.
func TestCompatWrite(t *testing.T) {
	out := os.Getenv("CHEMASSISTENT_COMPAT_OUT")
	if out == "" {
		t.Skip("CHEMASSISTENT_COMPAT_OUT is not set")
	}
	state := filepath.Join(out, "state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("LOCALAPPDATA", state)
	_ = os.RemoveAll(trainingDir())
	_ = os.MkdirAll(trainingDir(), 0o700)

	// Load from a scratch copy of the fixtures, write with Record into the real target.
	scratch := t.TempDir()
	t.Setenv("XDG_STATE_HOME", scratch)
	t.Setenv("LOCALAPPDATA", scratch)
	_ = os.MkdirAll(trainingDir(), 0o700)
	var files []string
	for _, file := range fixtureRecords(t) {
		raw, _ := os.ReadFile(file)
		_ = os.WriteFile(filepath.Join(trainingDir(), filepath.Base(file)), raw, 0o600)
		files = append(files, file)
	}
	loaded := map[string]*Data{}
	for _, file := range files {
		id := filepath.Base(file[:len(file)-len(".json")])
		if !compatRaw[id] {
			if loaded[id] = Load(id); loaded[id] == nil {
				t.Fatalf("cannot load %s", id)
			}
		}
	}
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("LOCALAPPDATA", state)
	for _, file := range files {
		id := filepath.Base(file[:len(file)-len(".json")])
		if compatRaw[id] {
			raw, _ := os.ReadFile(file)
			if err := os.WriteFile(filepath.Join(trainingDir(), id+".json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		d := loaded[id]
		turns := d.Turns
		if err := Record(id, Data{Messages: d.Messages, Tools: d.Tools, Events: d.Events, Ratings: d.Ratings, Turns: turns, Meta: d.Meta}); err != nil {
			t.Fatal(err)
		}
	}
	for name, o := range compatVariants {
		dir := filepath.Join(out, "export_"+name)
		summary, err := Export(dir, compatOptions(o))
		if err != nil {
			t.Fatal(err)
		}
		writeSummary(t, dir, summary)
	}
}
