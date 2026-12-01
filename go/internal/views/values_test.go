package views

import (
	"encoding/json"
	"math"
	"testing"
)

// Go-only tests of the Python-semantics helpers.

func TestPyStripAndTruthy(t *testing.T) {
	eq(t, pyStrip("\x1c a \n"), "a")
	for _, v := range []any{nil, false, "", 0, 0.0, json.Number("0"), json.Number("0.0"), []any{}, map[string]any{}, obj()} {
		if truthy(v) {
			t.Errorf("%#v should be falsy", v)
		}
	}
	for _, v := range []any{true, "0", 1, 0.5, json.Number("-1"), []any{nil}, obj("a", nil)} {
		if !truthy(v) {
			t.Errorf("%#v should be truthy", v)
		}
	}
}

func TestNumberLikePython(t *testing.T) {
	for _, c := range []struct {
		v    any
		want float64
		ok   bool
	}{
		{"12", 12, true}, {" 1e3 ", 1000, true}, {"1_0", 10, true}, {"_1", 0, false}, {"1__0", 0, false}, {"0x10", 0, false},
		{"nan", 0, false}, {"inf", 0, false}, {"-Infinity", 0, false}, {"", 0, false}, {"abc", 0, false}, {true, 0, false},
		{nil, 0, false}, {json.Number("2.5"), 2.5, true}, {3, 3, true}, {[]any{}, 0, false}, {"1e999", 0, false},
	} {
		got, ok := number(c.v)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("number(%#v) = %v, %v", c.v, got, ok)
		}
	}
	if f, ok := pyFloat("nan"); !ok || !math.IsNaN(f) {
		t.Fatal("float('nan') parses")
	}
}

func TestPyJSONDump(t *testing.T) {
	data := parse(t, `{"b": [1, 2.50, "é\n\u0001\"", null, true], "a": {"x": 1e2}}`)
	eq(t, pyJSONDump(data), `{"b": [1, 2.5, "é\n\u0001\"", null, true], "a": {"x": 100.0}}`)
	eq(t, pyRepr(parse(t, `{"k": ["v", 1.0, {"n": null}]}`)), `{'k': ['v', 1.0, {'n': None}]}`)
}

func TestKeyOrderSurvivesCopyAndPlain(t *testing.T) {
	data := parse(t, `{"z": {"y": 1, "x": 2}, "a": 3}`)
	equalStrings(t, keysOf(data), []string{"z", "a"})
	equalStrings(t, keysOf(dict(data["z"])), []string{"y", "x"})
	cp := cloneMap(data)
	equalStrings(t, keysOf(dict(cp["z"])), []string{"y", "x"})
	// a key added after parsing comes last, sorted
	cp["m"], cp["b"] = 1, 2
	equalStrings(t, keysOf(cp), []string{"z", "a", "b", "m"})
	if _, has := plain(data).(map[string]any)[OrderKey]; has {
		t.Fatal("plain drops the order key")
	}
}

func TestFloat64DecodedDataGivesTheSameModel(t *testing.T) {
	// encoding/json data (float64, no key order) works as long as no order matters: a sample
	raw := load(t, "sample_v401.json")
	text, _ := json.Marshal(plain(raw))
	var decoded map[string]any
	if err := json.Unmarshal(text, &decoded); err != nil {
		t.Fatal(err)
	}
	a := jsonOf(t, SampleView(raw, nil, ""))
	b := jsonOf(t, SampleView(decoded, nil, ""))
	if mustJSON(a) != mustJSON(b) {
		t.Fatalf("\n%s\n%s", mustJSON(a), mustJSON(b))
	}
}
