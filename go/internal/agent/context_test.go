package agent

import (
	"reflect"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

func TestContextBreakdown(t *testing.T) {
	tools := []map[string]any{{"type": "function"}} // [{"type":"function"}] = 21 chars
	cases := []struct {
		name string
		req  Request
		want map[string]any
	}{
		{"empty", Request{}, map[string]any{"system": 0, "tools": 0, "user": 0, "assistant": 0, "tool_results": 0, "images": 0}},
		{"all roles", Request{Tools: tools, Messages: []Message{
			{"role": "system", "content": "sys"},
			{"role": "user", "content": "héllo"},
			{"role": "assistant", "content": "ok", "reasoning_content": "abc", "tool_calls": []Message{
				{"id": "c1", "function": map[string]any{"name": "run", "arguments": `{"a":1}`}}}},
			{"role": "tool", "content": "result!"},
		}}, map[string]any{"system": 3, "tools": 21, "user": 5, "assistant": 2 + 3 + 3 + 7, "tool_results": 7, "images": 0}},
		{"content list", Request{Messages: []Message{
			{"role": "user", "content": []Message{
				{"type": "text", "text": "look"},
				{"type": "image_url", "image_url": map[string]any{"url": "data:xyz"}}}},
			{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "ab"},
				map[string]any{"type": "image_url"}}},
			{"role": "assistant", "content": nil, "tool_calls": []any{
				map[string]any{"function": map[string]any{"name": "x", "arguments": "yz"}}}},
		}}, map[string]any{"system": 0, "tools": 0, "user": 6, "assistant": 3, "tool_results": 0, "images": 2}},
	}
	for _, c := range cases {
		if got := ContextBreakdown(c.req); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestCompleteEntryHasContext(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "x"})
	defer server.Close()
	tools := []map[string]any{{"type": "function", "function": map[string]any{"name": "t"}}}
	res, err, _ := complete(t, server, Request{Tools: tools, Messages: []Message{
		{"role": "system", "content": "be brief"}, {"role": "user", "content": "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, ok := res.Entry["context"].(map[string]any)
	if !ok || ctx["system"].(int) != 8 || ctx["tools"].(int) == 0 || ctx["user"].(int) != 2 {
		t.Fatalf("context: %v", res.Entry)
	}
}
