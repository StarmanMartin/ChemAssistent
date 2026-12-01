package config

import (
	"encoding/json"
	"testing"
)

func TestMapKeepsTheKeyOrderThroughAReadWrite(t *testing.T) {
	src := `{
  "z": 1,
  "a": {
    "y": [],
    "b": {}
  },
  "unknown": [
    1,
    "two",
    null,
    true
  ],
  "m": 1.50
}`
	m, err := ParseMap([]byte(src))
	must(t, err)
	eq(t, m.Keys(), []string{"z", "a", "unknown", "m"}, "keys")
	out, err := Encode(m, true)
	must(t, err)
	// Same layout as Python's json.dumps(indent=2) — except the verbatim number text.
	if string(out) != src {
		t.Fatalf("got\n%s\nwant\n%s", out, src)
	}
	m.Set("z", "changed") // keeps its place
	m.Set("new", true)    // goes last
	m.Delete("a")
	eq(t, m.Keys(), []string{"z", "unknown", "m", "new"}, "keys after")
}

func TestEncodeEscapesLikePythonsEnsureAscii(t *testing.T) {
	m := MapOf("k", "pä ssß 日本語 😀 \"q\" \\ \n\t\x01\x7f/")
	out, err := Encode(m, true)
	must(t, err)
	want := "{\n  \"k\": \"p\\u00e4 ss\\u00df \\u65e5\\u672c\\u8a9e \\ud83d\\ude00 \\\"q\\\" \\\\ \\n\\t\\u0001\\u007f/\"\n}"
	if string(out) != want {
		t.Fatalf("got %s\nwant %s", out, want)
	}
	back, err := ParseMap(out)
	must(t, err)
	if back.Str("k") != m.Str("k") {
		t.Fatal("round trip")
	}
}

func TestEncodeValues(t *testing.T) {
	out, err := Encode(MapOf("i", 5, "f", 1.0, "n", nil, "l", []string{"a"}, "e", map[string]string{"b": "1", "a": "2"},
		"x", []any{}, "m", NewMap()), false)
	must(t, err)
	want := `{"i": 5, "f": 1.0, "n": null, "l": ["a"], "e": {"a": "2", "b": "1"}, "x": [], "m": {}}`
	if string(out) != want {
		t.Fatalf("%s", out)
	}
	if _, err := Encode(struct{}{}, true); err == nil {
		t.Fatal("unsupported type accepted")
	}
}

func TestPythonTruthiness(t *testing.T) {
	m, err := ParseMap([]byte(`{"a": 0, "b": "", "c": null, "d": [], "e": {}, "f": 0.0, "g": "x", "h": 2, "i": false, "j": [0]}`))
	must(t, err)
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "i"} {
		if m.Truthy(k) || m.Str(k) != "" {
			t.Fatalf("%s should be falsy", k)
		}
	}
	for _, k := range []string{"g", "h", "j"} {
		if !m.Truthy(k) {
			t.Fatalf("%s should be truthy", k)
		}
	}
	if m.Str("h") != "2" || m.Str("missing") != "" || !m.BoolDefault("missing", true) || m.BoolDefault("a", true) {
		t.Fatal("Str/BoolDefault")
	}
}

func TestParseRejectsBadJSON(t *testing.T) {
	for _, s := range []string{"", "{", `{"a":}`, `{"a": 1} x`, "[1,", `{"a" 1}`} {
		if _, err := ParseJSON([]byte(s)); err == nil {
			t.Fatalf("%q accepted", s)
		}
	}
	if _, err := ParseMap([]byte("[]")); err == nil {
		t.Fatal("array accepted as a map")
	}
	// duplicate keys: the last value wins, at the first position (like Python)
	m, err := ParseMap([]byte(`{"a": 1, "b": 2, "a": 3}`))
	must(t, err)
	eq(t, m.Keys(), []string{"a", "b"}, "keys")
	eq(t, m.Value("a"), json.Number("3"), "a")
}

func TestCloneIsDeep(t *testing.T) {
	m, _ := ParseMap([]byte(`{"a": {"b": [1, {"c": 2}]}}`))
	c := m.Clone()
	c.Value("a").(*Map).Set("b", "x")
	if _, ok := m.Value("a").(*Map).Value("b").([]any); !ok {
		t.Fatal("the original changed")
	}
}

// Floats as Python's repr writes them (json.dumps).
func TestEncodeFloatsLikePython(t *testing.T) {
	for value, want := range map[float64]string{1234567: "1234567.0", 1e15: "1000000000000000.0", 1e16: "1e+16",
		0.0001: "0.0001", 1e-5: "1e-05", 0.22: "0.22", -0.0: "0.0", 2.5e300: "2.5e+300"} {
		out, err := Encode(value, false)
		must(t, err)
		if string(out) != want {
			t.Errorf("%v: %s, want %s", value, out, want)
		}
	}
}
