package pyfmt

import (
	"encoding/json"
	"testing"
)

func TestQuoteLikePythonRepr(t *testing.T) {
	// Expected values printed by Python 3.14's repr(); the inputs are written
	// with escapes so no invisible character hides in this file.
	cases := []struct{ in, want string }{
		{"x", `'x'`},
		{"it's", `"it's"`},
		{"a'b\"c", `'a\'b"c'`},
		{"a\\b\n\t", `'a\\b\n\t'`},
		{"\x00\x7f", `'\x00\x7f'`},
		{"\u00d6lz \u00fc", "'\u00d6lz \u00fc'"},
		{"\u2028", "'" + `\u2028` + "'"}, // repr escapes U+2028 (LINE SEPARATOR)
		{"\U0001f600", "'\U0001f600'"},
	}
	for _, c := range cases {
		if got := Quote(c.in); got != c.want {
			t.Errorf("Quote(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestReprLikePython(t *testing.T) {
	// Expected values printed by Python's repr()/str().
	cases := []struct {
		in   any
		want string
	}{
		{nil, "None"},
		{true, "True"},
		{false, "False"},
		{"it's", `"it's"`},
		{json.Number("5"), "5"},
		{json.Number("-0"), "0"},
		{json.Number("007"), "7"},
		{json.Number("1.50"), "1.5"},
		{json.Number("1e16"), "1e+16"},
		{json.Number("1e-05"), "1e-05"},
		{json.Number("0.0001"), "0.0001"},
		{json.Number("100.0"), "100.0"},
		{1.0, "1.0"},
		{123456789012345680.0, "1.2345678901234568e+17"},
		{[]any{1.5, "a", nil, true, []any{}}, "[1.5, 'a', None, True, []]"},
		{[]string{"x", "y'z"}, `['x', "y'z"]`},
		{map[string]any{"b": []any{"c"}, "a": 1.5}, "{'a': 1.5, 'b': ['c']}"},
		{map[string]any{}, "{}"},
	}
	for _, c := range cases {
		if got := Repr(c.in); got != c.want {
			t.Errorf("Repr(%#v) = %s, want %s", c.in, got, c.want)
		}
	}
	if Str("plain") != "plain" || Str([]any{"a"}) != "['a']" {
		t.Error("Str")
	}
}
