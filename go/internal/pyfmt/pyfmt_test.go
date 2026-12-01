package pyfmt

import "testing"

func TestQuoteLikePythonRepr(t *testing.T) {
	// Expected values printed by Python 3.14's repr(); the inputs are written
	// with escapes so no invisible character hides in this file.
	cases := []struct{ in, want string }{
		{"x", `'x'`},
		{"it's", `"it's"`},
		{"a'b\"c", `'a\'b"c'`},
		{"a\\b\n\t", `'a\\b\n\t'`},
		{"\x00\x7f", `'\x00\x7f'`},
		{"Ölz ü", "'Ölz ü'"},
		{" ", `' '`},
		{"\U0001f600", "'\U0001f600'"},
	}
	for _, c := range cases {
		if got := Quote(c.in); got != c.want {
			t.Errorf("Quote(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
