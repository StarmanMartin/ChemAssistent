package agent

import "testing"

func TestPyDumpsDoesNotEscapeHTML(t *testing.T) {
	// json.dumps('a<b & c>d') == '"a<b & c>d"'
	if got := pyDumps("a<b & c>d"); got != `"a<b & c>d"` {
		t.Error(got)
	}
}
