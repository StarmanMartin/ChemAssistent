package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// astTable is what Python's ast.parse says (checked by hand with the dev venv's python; the Go tests
// never start Python): true = parses.
var astTable = []struct {
	code string
	ok   bool
}{
	{"x = 1", true},
	{"result = [1, 2]", true},
	{"result = {'a': 1}", true},
	{"x = (", false},
	{"def f(:\n    pass", false},
	{"print('a'", false},
	{"for i in range(3):\nprint(i)", false},
	{"x = = 1", false},
	{"if True:\n    y = 1\n  z = 2", false},
}

func tableKernel() *fakeKernel {
	k := goodKernel(nil)
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) != "_ca_codecheck" {
			return Reply{Status: "ok"}, nil
		}
		got := decodeStr(code)
		for _, row := range astTable {
			if row.code == got {
				if row.ok {
					return jsonReply(map[string]any{"ok": true, "error": ""}), nil
				}
				return jsonReply(map[string]any{"ok": false, "error": "SyntaxError: invalid syntax (line 1)"}), nil
			}
		}
		return Reply{}, fmt.Errorf("code not in the table: %q", got)
	}
	return k
}

func TestCheckerRejectsWhatAstParseRejects(t *testing.T) {
	c := &Checker{Runtime: newRT(tableKernel())}
	for _, row := range astTable {
		if err := c.Check(row.code); (err == nil) != row.ok {
			t.Errorf("%q: err %v, ast.parse accepts %v", row.code, err, row.ok)
		}
	}
	if c.Err() != nil {
		t.Fatal(c.Err())
	}
}

func TestExportWithTheKernelChecker(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	type m = map[string]any
	good := 0
	for i, row := range astTable {
		id := fmt.Sprintf("c%d", i)
		raw := `{"purpose": "p", "code": ` + string(mustJSON(row.code)) + `}`
		tc := m{"id": "t1", "type": "function", "function": m{"name": "execute_python", "arguments": raw}}
		ev := training.NewEvent("t1", "execute_python", "chemotion", "p", row.code)
		okv := true
		if _, err := training.Decide(ev, training.Decision{Decision: "run", ExecutedCode: row.code, OK: &okv}); err != nil {
			t.Fatal(err)
		}
		messages := []any{
			m{"role": "system", "content": "SYS"},
			m{"role": "user", "content": fmt.Sprintf("question %d", i)},
			m{"role": "assistant", "content": "ok", "tool_calls": []any{tc}},
			m{"role": "tool", "tool_call_id": "t1", "content": training.RanText},
			m{"role": "assistant", "content": "done"},
		}
		err := training.Record(id, training.Data{Messages: messages, Tools: []any{m{"type": "function"}},
			Events: map[string]*training.Event{"t1": ev}, Turns: []training.Turn{{Outcome: "done", At: 1}},
			Meta: m{"agent": "api"}})
		if err != nil {
			t.Fatal(err)
		}
		if row.ok {
			good++
		}
	}
	checker := &Checker{Runtime: newRT(tableKernel())}
	sum, err := training.Export(filepath.Join(root, "out"), training.Options{Checker: checker})
	if err != nil {
		t.Fatal(err)
	}
	if checker.Err() != nil {
		t.Fatal(checker.Err())
	}
	if sum.Conversations != len(astTable) || sum.Used != good {
		t.Fatalf("used %d of %d, want %d: %s", sum.Used, sum.Conversations, good, sum.Text())
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
