package notebook

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func toolCall(id, name string, args map[string]any) map[string]any {
	a, _ := json.Marshal(args)
	return map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(a)}}
}

func flag(b bool) *bool          { return &b }
func seconds(f float64) *float64 { return &f }

// sample is a conversation with two snippets (one ran with output, figure and result, one was
// rejected), a job report, an attachment and a note.
func sample(t *testing.T) *Doc {
	t.Helper()
	messages := []json.RawMessage{
		raw(t, map[string]any{"role": "user", "content": "Show my samples" + tools.AttachmentNote + "- /tmp/a.csv (12 bytes)\n"}),
		raw(t, map[string]any{"role": "assistant", "content": "Let me look.", "reasoning_content": "hm",
			"tool_calls": []any{toolCall("call_1", "execute_python", map[string]any{"purpose": "List", "code": "result = 1"})}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_1", "content": tools.RanText + "\nPrinted output:\nhello"}),
		raw(t, map[string]any{"role": "assistant", "content": "Done. Anything else?"}),
		raw(t, map[string]any{"role": "user", "content": "Delete it"}),
		raw(t, map[string]any{"role": "assistant", "content": nil,
			"tool_calls": []any{toolCall("call_2", "execute_python", map[string]any{"purpose": "Delete", "code": "sample.delete()"})}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "call_2", "content": "The user rejected the code; it did not run. Reason: no"}),
		raw(t, map[string]any{"role": "user", "content": jobs.ReportHeader + "Job a done\nlines"}),
		raw(t, map[string]any{"role": "assistant", "content": "The job finished."}),
	}
	return &Doc{ID: "20260101-120000-abc123", Title: "Show my samples", Model: "alias.complex-local", Agent: "api", Session: "",
		Created: 1700000000.5, Updated: 1700000100.25, Roots: []string{"/tmp/a.csv"}, Messages: messages,
		Cards: []Card{
			{CallID: "call_1", Number: 1, Purpose: "List", RawPurpose: "List", Tool: "", Target: "chemotion", Language: "python",
				Time: "15:04:05", State: StateDone, Status: "Ran in 0.3 s.", Decision: "edited", OriginalCode: "result = 0",
				DurationS: seconds(0.3), OK: flag(true), Code: "result = 1", Stdout: "hello\n", Result: json.RawMessage(`{"id":1,"url":"http://x/1"}`),
				Value: "42", HasValue: true, Images: []string{"iVBORw0KGgo="}, Files: []string{"/tmp/ex/fig.png"},
				Notes: []string{"2 files copied"}, NotebookURL: "http://jupyter/lab/tree/x.ipynb", NewKernel: true},
			{CallID: "call_2", Number: 2, Purpose: "Delete", RawPurpose: "Delete", Target: "chemotion", Language: "python",
				Time: "15:05:00", State: StateRejected, Status: "Rejected: no. The code did not run.", Decision: "rejected", Code: "sample.delete()"},
		},
		Notes: []Note{{After: 5, Text: "Model: other", Icon: "emblem-synchronizing-symbolic", CSS: "dim"}},
	}
}

func TestRoundTrip(t *testing.T) {
	doc := sample(t)
	data, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) || !bytes.HasSuffix(data, []byte("}\n")) {
		t.Fatalf("not JSON: %s", data)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	// Messages equal as JSON values.
	if len(back.Messages) != len(doc.Messages) {
		t.Fatalf("messages %d != %d", len(back.Messages), len(doc.Messages))
	}
	for i := range doc.Messages {
		var a, b any
		_ = json.Unmarshal(doc.Messages[i], &a)
		_ = json.Unmarshal(back.Messages[i], &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("message %d: %s != %s", i, doc.Messages[i], back.Messages[i])
		}
	}
	back.Messages = doc.Messages
	if !reflect.DeepEqual(back, doc) {
		t.Errorf("round trip differs:\n got %+v\nwant %+v", back, doc)
	}
	// And again: the second file is the first, byte for byte.
	again, _ := Marshal(back)
	if !bytes.Equal(again, data) {
		t.Error("marshal is not stable")
	}
}

type nb struct {
	Cells []struct {
		CellType string `json:"cell_type"`
		ID       string `json:"id"`
		Metadata struct {
			C map[string]any `json:"chemassistent"`
		} `json:"metadata"`
		Source         []string         `json:"source"`
		ExecutionCount *int             `json:"execution_count"`
		Outputs        []map[string]any `json:"outputs"`
	} `json:"cells"`
	NBFormat      int `json:"nbformat"`
	NBFormatMinor int `json:"nbformat_minor"`
}

// userText is the message inside a user cell's box (T41): what follows the "You" label up to the next
// blank line.
func userText(source string) string {
	_, rest, ok := strings.Cut(source, "**🧑 You**\n\n")
	if !ok {
		return source
	}
	text, _, _ := strings.Cut(rest, "\n\n")
	return text
}

func TestNbformatShape(t *testing.T) {
	data, _ := Marshal(sample(t))
	var n nb
	if err := json.Unmarshal(data, &n); err != nil {
		t.Fatal(err)
	}
	if n.NBFormat != 4 || n.NBFormatMinor != 5 {
		t.Fatalf("nbformat %d.%d", n.NBFormat, n.NBFormatMinor)
	}
	var roles []string
	ids := map[string]bool{}
	for _, c := range n.Cells {
		if c.ID == "" || ids[c.ID] || len(c.ID) > 64 {
			t.Errorf("bad cell id %q", c.ID)
		}
		ids[c.ID] = true
		roles = append(roles, c.CellType[:1]+":"+c.Metadata.C["role"].(string))
		if c.CellType == "code" && (c.Outputs == nil || c.Source == nil) {
			t.Errorf("code cell without outputs/source: %+v", c)
		}
	}
	if got := strings.Join(roles, " "); got != "m:user m:assistant c:code m:assistant m:user m:note c:code m:note m:assistant" {
		t.Errorf("cells = %s", got)
	}
	first := n.Cells[0]
	if userText(strings.Join(first.Source, "")) != "Show my samples" || first.Metadata.C["attachments"] == nil {
		t.Errorf("user cell = %+v", first)
	}
	code := n.Cells[2]
	if code.CellType != "code" || strings.Join(code.Source, "") != "result = 1" || code.ExecutionCount == nil || *code.ExecutionCount != 1 {
		t.Fatalf("code cell = %+v", code)
	}
	kinds := map[string]int{}
	for _, o := range code.Outputs {
		kinds[o["output_type"].(string)]++
	}
	if kinds["stream"] != 1 || kinds["execute_result"] != 1 || kinds["display_data"] != 2 {
		t.Errorf("outputs = %v", kinds)
	}
	for _, c := range n.Cells {
		if c.CellType == "code" && c.Metadata.C["state"] == StateRejected && c.ExecutionCount != nil {
			t.Error("a rejected cell has an execution count")
		}
	}
}

func TestParseRejectsOtherNotebooks(t *testing.T) {
	for _, text := range []string{`{}`, `[]`, `not json`, `{"nbformat": 4, "cells": [], "metadata": {}}`,
		`{"nbformat": 3, "metadata": {"chemassistent": {}}}`} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s parsed", text)
		}
	}
}

func TestSourceAsStringAndLists(t *testing.T) {
	for _, src := range []string{`"a\nb"`, `["a\n","b"]`} {
		text := `{"nbformat":4,"nbformat_minor":5,"metadata":{"chemassistent":{"format":1,"id":"x","messages":[]}},"cells":[
		 {"cell_type":"code","id":"1","metadata":{"chemassistent":{"role":"code","number":3,"state":"done"}},"execution_count":3,"outputs":[
		  {"output_type":"stream","name":"stdout","text":"hi\n"},{"output_type":"error","ename":"E","evalue":"e","traceback":["l1","l2"]}],"source":` + src + `}]}`
		d, err := Parse([]byte(text))
		if err != nil || len(d.Cards) != 1 {
			t.Fatalf("%v %+v", err, d)
		}
		c := d.Cards[0]
		if c.Code != "a\nb" || c.Stdout != "hi\n" || c.Error != "l1\nl2" || c.Number != 3 {
			t.Errorf("%+v", c)
		}
	}
}

// A conversation of the old format (no cards): the code cells come from the tool calls, the tool
// answers are their outputs.
func TestCompleteMakesCardsFromTheMessages(t *testing.T) {
	doc := sample(t)
	doc.Cards, doc.Notes = nil, nil
	doc.Legacy = true
	data, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	back, _ := Parse(data)
	if len(back.Cards) != 2 {
		t.Fatalf("%d cards", len(back.Cards))
	}
	a, b := back.Cards[0], back.Cards[1]
	if a.CallID != "call_1" || a.Code != "result = 1" || a.Purpose != "List" || a.State != StateDone || !strings.Contains(a.Stdout, "Printed output:\nhello") ||
		a.OK == nil || !*a.OK || !a.Synthesized || a.Number != 1 || a.Turn != 1 {
		t.Errorf("a = %+v", a)
	}
	if b.CallID != "call_2" || b.State != StateRejected || b.Code != "sample.delete()" || b.Number != 2 || len(b.Notes) != 1 ||
		b.Status != "Rejected: no. The code did not run." {
		t.Errorf("b = %+v", b)
	}
}

// A doc the app wrote gets no made-up cards: an execute_* call without a record never had a card (no
// JupyterLab), and numbering one after the recorded cards would renumber it at every save.
func TestCompleteMakesNoCardsForAppDocs(t *testing.T) {
	doc := sample(t)
	recorded := doc.Cards[:1]
	doc.Cards = recorded
	if cards := Complete(doc); len(cards) != 1 || cards[0].CallID != recorded[0].CallID {
		t.Fatalf("%+v", cards)
	}
	data, _ := Marshal(doc)
	back, _ := Parse(data)
	if len(back.Cards) != 1 || back.Cards[0].Number != recorded[0].Number {
		t.Errorf("%+v", back.Cards)
	}
}

func TestRejectedStatus(t *testing.T) {
	for answer, want := range map[string]string{
		"The user rejected the code; it did not run. Reason: wrong sample":                                      "Rejected: wrong sample. The code did not run.",
		"The user rejected the MCP call; it did not run. No reason was given; ask the user what to do instead.": "Rejected. The MCP call did not run.",
		"The user rejected the code; it did not run. Reason:   ":                                                "Rejected. The code did not run.",
		"something else": "Rejected. The code did not run.",
	} {
		if got := RejectedStatus(answer); got != want {
			t.Errorf("%q: %q", answer, got)
		}
	}
}

func TestCardsWithoutCallIdFollowTheirTurn(t *testing.T) {
	doc := &Doc{ID: "x", Messages: []json.RawMessage{
		raw(t, map[string]any{"role": "user", "content": "one"}), raw(t, map[string]any{"role": "assistant", "content": "a1"}),
		raw(t, map[string]any{"role": "user", "content": "two"}), raw(t, map[string]any{"role": "assistant", "content": "a2"})},
		Cards: []Card{{Number: 1, Turn: 2, Target: "chemotion", State: StateDone, Code: "x"}, {Number: 2, Turn: 9, Target: "chemotion", State: StateDone, Code: "y"}}}
	data, _ := Marshal(doc)
	var n nb
	_ = json.Unmarshal(data, &n)
	var order []string
	for _, c := range n.Cells {
		order = append(order, userText(strings.Join(c.Source, "")))
	}
	if got := strings.Join(order, ","); got != "one,a1,two,x,a2,y" {
		t.Errorf("order = %s", got)
	}
	back, _ := Parse(data)
	if len(back.Cards) != 2 || back.Cards[0].Turn != 2 {
		t.Errorf("%+v", back.Cards)
	}
}

func TestUserTurns(t *testing.T) {
	doc := sample(t)
	if n := UserTurns(doc.Messages); n != 2 {
		t.Errorf("turns = %d", n)
	}
}

func TestEmptyDocIsValid(t *testing.T) {
	data, err := Marshal(&Doc{ID: "e"})
	if err != nil {
		t.Fatal(err)
	}
	var n nb
	if err := json.Unmarshal(data, &n); err != nil || n.Cells == nil {
		t.Fatalf("%v %s", err, data)
	}
	if !strings.Contains(string(data), `"cells": []`) {
		t.Errorf("%s", data)
	}
	back, err := Parse(data)
	if err != nil || len(back.Messages) != 0 || back.Agent != "api" {
		t.Errorf("%v %+v", err, back)
	}
}

// A figure above MaxFigureBytes is not stored: the cell says so, and the note survives a re-save.
func TestLargeFigureIsNotStored(t *testing.T) {
	big := strings.Repeat("QUFB", MaxFigureBytes/3+10) // > MaxFigureBytes decoded
	doc := &Doc{ID: "f", Agent: "api", Cards: []Card{{Number: 1, Target: "jupyter", State: StateDone, Code: "x", Images: []string{"small", big}}}}
	data, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(big[:100])) {
		t.Fatal("the large figure was stored")
	}
	back, _ := Parse(data)
	c := back.Cards[0]
	if len(c.Images) != 1 || c.Images[0] != "small" || len(c.Omitted) != 1 || !strings.HasPrefix(c.Omitted[0], "figure not stored (") ||
		!strings.Contains(c.Omitted[0], "MB)") {
		t.Fatalf("%+v", c)
	}
	again, _ := Marshal(back)
	if !bytes.Equal(again, data) {
		t.Error("not stable after a re-save")
	}
	if len(doc.Cards[0].Images) != 2 {
		t.Error("the caller's card was changed")
	}
}

func TestUsageMetadataRoundTripAndOptional(t *testing.T) {
	doc := sample(t)
	doc.Usage = map[string]any{"input_tokens": float64(1200), "output_tokens": float64(34), "cached_tokens": nil, "requests": float64(2)}
	data, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Usage, doc.Usage) {
		t.Errorf("usage %+v", back.Usage)
	}
	// No usage: the key is absent and the file still loads (format stays 1).
	doc.Usage = nil
	data, _ = Marshal(doc)
	if bytes.Contains(data, []byte(`"usage"`)) {
		t.Error("usage key written without usage")
	}
	if back, err = Parse(data); err != nil || back.Usage != nil {
		t.Errorf("%v %+v", err, back.Usage)
	}
}
