package notebook

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func subDoc(t *testing.T) *Doc {
	t.Helper()
	d := sample(t)
	d.Messages = append(d.Messages,
		raw(t, map[string]any{"role": "user", "content": "Do two things"}),
		raw(t, map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
			toolCall("call_d1", "delegate_task", map[string]any{"task": "Count samples"}),
			toolCall("call_d2", "delegate_task", map[string]any{"task": "Count reactions"})}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_d1", "content": "Subagent 1 finished.\n\n12"}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_d2", "content": "Subagent 2 failed: boom"}),
		raw(t, map[string]any{"role": "assistant", "content": "Both done."}))
	d.Cards = append(d.Cards,
		// the child's call id equals the main agent's call_1: it must not be taken for the main card
		Card{CallID: "call_1", Subagent: "call_d1", Number: 3, Purpose: "Count", Target: "chemotion", Language: "python", State: StateDone, Code: "print(12)", Stdout: "12\n"},
		Card{CallID: "x", Subagent: "call_d2", Number: 4, Purpose: "Fail", Target: "chemotion", Language: "python", State: StateFailed, Code: "1/0", Error: "ZeroDivisionError"})
	d.Subagents = []SubagentRecord{
		{ID: "call_d1", Index: 1, Task: "Count samples", State: SubagentDone, Answer: "12 samples",
			Messages: []json.RawMessage{raw(t, map[string]any{"role": "user", "content": "Count samples"})}, Usage: []map[string]any{{"prompt_tokens": 10.0, "subagent": 1.0}}},
		{ID: "call_d2", Index: 2, Task: "Count reactions", State: SubagentFailed, Error: "boom"},
		{ID: "orphan", Index: 3, Task: "Never called", State: SubagentStopped},
	}
	return d
}

func roles(t *testing.T, data []byte) []string {
	t.Helper()
	var nb struct {
		Cells []struct {
			CellType string `json:"cell_type"`
			Metadata struct {
				Chemassistent struct {
					Role     string `json:"role"`
					Subagent string `json:"subagent"`
				} `json:"chemassistent"`
			} `json:"metadata"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(data, &nb); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range nb.Cells {
		r := c.Metadata.Chemassistent.Role
		out = append(out, r)
	}
	return out
}

func TestSubagentsCellLayoutAndRoundTrip(t *testing.T) {
	doc := subDoc(t)
	data, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(roles(t, data), ",")
	// ... user "Do two things", then block 1, block 2, the answer, then the orphan record at the end.
	if part := "user,subagent,code,subagent-answer,subagent,code,subagent-answer,assistant"; !strings.Contains(got, part) {
		t.Fatalf("layout\n got %s\nwant …%s", got, part)
	}
	if !strings.HasSuffix(got, "subagent,subagent-answer") {
		t.Errorf("the record without a call goes last: %s", got)
	}
	if !strings.Contains(string(data), "**↳ Subagent 1:** Count samples") {
		t.Error("intro cell text")
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(back.Subagents) // (raw messages are compared compacted)
	wantJSON, _ := json.Marshal(doc.Subagents)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("records\n got %s\nwant %s", gotJSON, wantJSON)
	}
	var subs []string
	main := 0
	for _, c := range back.Cards {
		if c.Subagent != "" {
			subs = append(subs, c.Subagent)
		} else {
			main++
		}
	}
	if !reflect.DeepEqual(subs, []string{"call_d1", "call_d2"}) || main != 2 {
		t.Errorf("cards: subagent %v, main %d", subs, main)
	}
	again, err := Marshal(back)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Error("a second round trip changes the file")
	}
}

func TestSubagentsOptionalAndOldNotebooks(t *testing.T) {
	data, err := Marshal(sample(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"subagents"`, `"subagent"`} {
		if strings.Contains(string(data), k) {
			t.Errorf("%s written for a conversation without subagents", k)
		}
	}
	d, err := Parse(data)
	if err != nil || len(d.Subagents) != 0 {
		t.Fatalf("parse: %v %v", err, d.Subagents)
	}
}

func TestCompleteIgnoresDelegateTask(t *testing.T) {
	d := subDoc(t)
	d.Legacy = true
	d.Cards = nil
	cards := Complete(d)
	for _, c := range cards {
		if c.Tool == "delegate_task" || strings.Contains(c.Purpose, "delegate") {
			t.Errorf("card from delegate_task: %+v", c)
		}
	}
	if len(cards) != 2 {
		t.Errorf("%d cards, want the 2 execute_python ones", len(cards))
	}
}

// Two delegate_task calls with the same id (in different turns) each get their own record, in Index
// order; the record's CallID is the call it belongs to.
func TestSubagentsWithARepeatedCallID(t *testing.T) {
	d := &Doc{ID: "x", Messages: []json.RawMessage{
		raw(t, map[string]any{"role": "user", "content": "one"}),
		raw(t, map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{toolCall("call_1", "delegate_task", map[string]any{"task": "first"})}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "Subagent 1 finished."}),
		raw(t, map[string]any{"role": "user", "content": "two"}),
		raw(t, map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{toolCall("call_1", "delegate_task", map[string]any{"task": "second"})}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "Subagent 2 finished."}),
	}, Subagents: []SubagentRecord{
		{ID: "call_1-2", CallID: "call_1", Index: 2, Task: "second", State: SubagentDone, Answer: "B"},
		{ID: "call_1", Index: 1, Task: "first", State: SubagentDone, Answer: "A"},
	}}
	data, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var n nb
	_ = json.Unmarshal(data, &n)
	var order []string
	for _, c := range n.Cells {
		order = append(order, userText(strings.Join(c.Source, "")))
	}
	got := strings.Join(order, "|")
	if want := "one|**↳ Subagent 1:** first|A|two|**↳ Subagent 2:** second|B"; got != want {
		t.Fatalf("cells %q, want %q", got, want)
	}
	back, _ := Parse(data)
	if len(back.Subagents) != 2 || back.Subagents[0].CallID != "call_1" && back.Subagents[1].CallID != "call_1" {
		t.Fatalf("%+v", back.Subagents)
	}
}
