package executor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCompactDumps(t *testing.T) {
	long := strings.Repeat("x", 2100)
	var items []string
	for i := 0; i < 30; i++ {
		items = append(items, fmt.Sprint(i))
	}
	cases := []struct {
		name, in, want string
		clipped        bool
	}{
		{"order kept, empties dropped", `{"z":1,"a":null,"m":"","b":[],"c":{},"y":{"q":null,"k":2.50},"d":false,"e":0}`, `{"z":1,"y":{"k":2.50},"d":false,"e":0}`, false},
		{"list items kept even when empty", `{"l":[null,"",{},[],1]}`, `{"l":[null,"",{},[],1]}`, false},
		{"nested emptied dict dropped", `{"a":{"b":{"c":null}},"k":1}`, `{"k":1}`, false},
		{"list cut", `[` + strings.Join(items, ",") + `]`, `[` + strings.Join(items[:25], ",") + `,"… 5 more"]`, true},
		{"nested list cut", `{"r":{"l":[` + strings.Join(items, ",") + `]}}`, `{"r":{"l":[` + strings.Join(items[:25], ",") + `,"… 5 more"]}}`, true},
		{"exactly 25", `[` + strings.Join(items[:25], ",") + `]`, `[` + strings.Join(items[:25], ",") + `]`, false},
		{"string clipped", `{"s":"` + long + `"}`, `{"s":"` + long[:2000] + `… (100 more characters)"}`, true},
		{"unicode unescaped", `{"n":"Größe <b>"}`, `{"n":"Größe <b>"}`, false},
		{"scalar", `"hi"`, `"hi"`, false},
		{"null root", `null`, `null`, false},
	}
	for _, c := range cases {
		got, clipped, err := compactDumps([]byte(c.in))
		if err != nil || got != c.want || clipped != c.clipped {
			t.Errorf("%s: got %q clipped=%v err=%v\nwant %q clipped=%v", c.name, got, clipped, err, c.want, c.clipped)
		}
	}
	if _, _, err := compactDumps([]byte(`{"a":1} x`)); err == nil {
		t.Error("trailing data accepted")
	}
}

func TestChemotionAnswerText(t *testing.T) {
	req := Request{Target: TargetChemotion, Tool: "chemotion_get_sample", Code: "x"}
	res := Result{OK: true, Result: json.RawMessage(`{"id": 7, "name": "S", "tags": [], "note": null}`), Saved: []string{"chemotion_result_1.json"}}
	if got, want := AnswerText(req, res), `result = {"id":7,"name":"S"}`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	// clipped: the file line comes
	var items []string
	for i := 0; i < 40; i++ {
		items = append(items, "1")
	}
	res.Result = json.RawMessage("[" + strings.Join(items, ",") + "]")
	got := AnswerText(req, res)
	if !strings.Contains(got, `"… 15 more"]`) || !strings.HasSuffix(got, "full result in `exchange`: chemotion_result_1.json") || strings.Contains(got, "The user sees") {
		t.Errorf("clipped answer: %q", got)
	}
	// failure
	res = Result{Error: "Traceback (most recent call last):\n  File \"<cell>\", line 3, in <module>\n    boom()\nValueError: bad id\n"}
	if got, want := AnswerText(req, res), "Error: ValueError: bad id\nFile \"<cell>\", line 3, in <module>"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if got := AnswerText(req, Result{Error: "Chemotion is not configured"}); got != "Error: Chemotion is not configured" {
		t.Errorf("got %q", got)
	}
	// no result, notes and stdout survive
	got = AnswerText(req, Result{OK: true, Stdout: "hi\n", Notes: []string{"note"}})
	if got != "Printed output:\nhi\n\n\n`result` was not set.\n\nnote" {
		t.Errorf("got %q", got)
	}
	// plain execute_python (no tool prefix) keeps the full text
	plain := AnswerText(Request{Target: TargetChemotion, Code: "x"}, Result{OK: true, Result: json.RawMessage(`{"a": null}`)})
	if !strings.Contains(plain, "The user sees this output") || !strings.Contains(plain, "\"a\": null") {
		t.Errorf("plain answer changed: %q", plain)
	}
}
