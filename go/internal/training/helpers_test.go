package training

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// stateDir redirects every folder of the app into a throwaway directory.
func stateDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	return root
}

type m = map[string]any

func call(id, code string, extra ...string) m {
	name := "execute_python"
	if len(extra) > 0 {
		name = extra[0]
	}
	// Python's json.dumps order: purpose, code
	raw := `{"purpose": "p", "code": ` + string(mustJSON(code)) + `}`
	return m{"id": id, "type": "function", "function": m{"name": name, "arguments": raw}}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func assistant(content any, calls ...m) m {
	msg := m{"role": "assistant", "content": content}
	if len(calls) > 0 {
		list := make([]any, len(calls))
		for i, c := range calls {
			list[i] = c
		}
		msg["tool_calls"] = list
	}
	return msg
}

func toolMsg(id string, text ...string) m {
	t := RanText
	if len(text) > 0 {
		t = text[0]
	}
	return m{"role": "tool", "tool_call_id": id, "content": t}
}

func user(text string) m { return m{"role": "user", "content": text} }

// event is the test helper of the same name in test_training.py.
func event(id, decision string, ok bool, original, executed, tool string) *Event {
	ev := NewEvent(id, tool, "chemotion", "p", original)
	if executed == "" {
		executed = original
	}
	var okp *bool
	if decision != "rejected" && decision != "abandoned" {
		okp = &ok
	}
	errText := ""
	if !ok {
		errText = "boom"
	}
	if _, err := Decide(ev, Decision{Decision: decision, ExecutedCode: executed, OK: okp, Error: errText}); err != nil {
		panic(err)
	}
	return ev
}

func good(id, code string) *Event { return event(id, "run", true, code, "", "execute_python") }

type recOpt struct {
	events  []*Event
	ratings map[int]int
	turns   []string
	meta    map[string]any
}

func rec(t *testing.T, cid string, messages []any, opt recOpt) {
	t.Helper()
	all := append([]any{m{"role": "system", "content": "SYS"}}, messages...)
	events := map[string]*Event{}
	for _, e := range opt.events {
		events[e.CallID] = e
	}
	turns := []Turn{}
	if opt.turns == nil {
		opt.turns = []string{"done"}
	}
	for _, o := range opt.turns {
		turns = append(turns, Turn{Outcome: o, At: 1.0})
	}
	meta := opt.meta
	if meta == nil {
		meta = m{"agent": "api"}
	}
	err := Record(cid, Data{Messages: all, Tools: []any{m{"type": "function"}}, Events: events,
		Ratings: opt.ratings, Turns: turns, Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
}

func msgs(items ...any) []any { return items }

func simple(t *testing.T, cid, code string) {
	t.Helper()
	rec(t, cid, msgs(user("hi "+cid), assistant("ok", call("t1", code)), toolMsg("t1"), assistant("done")),
		recOpt{events: []*Event{good("t1", code)}})
}

func readRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func trainingDir() string { return paths.TrainingDir() }

// exportTo runs Export into <tmp>/out with test defaults.
func exportTo(t *testing.T, o Options) (*ExportSummary, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	if o.Checker == nil {
		o.Checker = StubChecker{Reject: []string{"def (:"}}
	}
	root := filepath.Dir(os.Getenv("HOME"))
	if o.Dirs == (Dirs{}) {
		o.Dirs = Dirs{State: filepath.Join(root, "state"), Workspace: filepath.Join(root, "app", "workspace"),
			Skills: filepath.Join(root, "app", "skills"), Home: filepath.Join(root, "home")}
	}
	summary, err := Export(out, o)
	if err != nil {
		t.Fatal(err)
	}
	return summary, out
}

func roles(messages any) []string {
	var out []string
	for _, x := range messages.([]any) {
		out = append(out, x.(map[string]any)["role"].(string))
	}
	return out
}

func contents(messages any) []any {
	var out []any
	for _, x := range messages.([]any) {
		out = append(out, x.(map[string]any)["content"])
	}
	return out
}
