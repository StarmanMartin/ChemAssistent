package training

import "testing"

func TestWindowsPathsMatchBothSeparatorsAndAnyCase(t *testing.T) {
	re := pathPattern(`C:\Users\Ana Ölz\AppData`)
	for _, text := range []string{`C:\Users\Ana Ölz\AppData\x`, `C:/Users/Ana Ölz/AppData/x`, `c:\users\ana ölz\appdata`} {
		if !re.MatchString(text) {
			t.Errorf("not matched: %s", text)
		}
	}
	if pathPattern("/home/ana").MatchString("/HOME/ana") {
		t.Error("a POSIX path is case sensitive")
	}
}
