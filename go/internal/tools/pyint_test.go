package tools

import (
	"testing"
)

func TestPyIntAcceptsOnlyPythonIntLiterals(t *testing.T) {
	for in, want := range map[string]int{"5": 5, " 7 ": 7, "+3": 3, "-2": -2, "1_000": 1000} {
		if got, err := pyInt(in); err != nil || got != want {
			t.Errorf("pyInt(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"_5", "1__0", "5_", "+_5", "1.5", "x"} {
		if _, err := pyInt(in); err == nil {
			t.Errorf("pyInt(%q) must fail like Python's int()", in)
		}
	}
}

func TestPyIntClampsWhatIntCannotHold(t *testing.T) {
	if n, err := pyInt("99999999999999999999999"); err != nil || n != intCap {
		t.Errorf("%d %v", n, err)
	}
	if n, err := pyInt("-99999999999999999999999"); err != nil || n != -intCap {
		t.Errorf("%d %v", n, err)
	}
}
