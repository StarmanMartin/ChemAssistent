package agent

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
)

// The expected values come from agent.py (go/testdata/compat/make_agent_client.py).

func loadCases(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/compat/agent_client/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// same compares through JSON, so int64/float64/Message variants do not matter.
func same(t *testing.T, name string, got, want any) {
	t.Helper()
	var g, w any
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(raw, &g)
	raw, _ = json.Marshal(want)
	json.Unmarshal(raw, &w)
	if !reflect.DeepEqual(g, w) {
		gj, _ := json.MarshalIndent(g, "", " ")
		wj, _ := json.MarshalIndent(w, "", " ")
		t.Errorf("%s:\n got %s\nwant %s", name, gj, wj)
	}
}

func TestCompatMessageHelpers(t *testing.T) {
	cases := loadCases(t)
	for _, c := range decode[[]struct {
		Content any
		Out     string
	}](t, cases["message_text"]) {
		if got := MessageText(c.Content); got != c.Out {
			t.Errorf("MessageText(%v) = %q, want %q", c.Content, got, c.Out)
		}
	}
	for _, c := range decode[[]struct {
		Source         Message
		Out            string
		Placeholder    Message
		PlaceholderWhy Message `json:"placeholder_why"`
	}](t, cases["image_label"]) {
		if got := ImageLabel(c.Source); got != c.Out {
			t.Errorf("ImageLabel(%v) = %q, want %q", c.Source, got, c.Out)
		}
		same(t, "placeholder", ImagePlaceholder(c.Source, ImageGone), c.Placeholder)
		same(t, "placeholder why", ImagePlaceholder(c.Source, NoImagesWhy), c.PlaceholderWhy)
	}
	for _, c := range decode[[]struct {
		Messages []Message
		Out      bool
	}](t, cases["has_images"]) {
		if got := HasImages(c.Messages); got != c.Out {
			t.Errorf("HasImages = %v, want %v", got, c.Out)
		}
	}
	for _, c := range decode[[]struct {
		Messages []Message
		Why      string
		Out      []Message
	}](t, cases["without_images"]) {
		before, _ := json.Marshal(c.Messages)
		same(t, "WithoutImages", WithoutImages(c.Messages, c.Why), c.Out)
		after, _ := json.Marshal(c.Messages)
		if string(before) != string(after) {
			t.Error("WithoutImages changed its input")
		}
	}
	rm := decode[struct {
		Messages []Message
		Out      []Message
	}](t, cases["request_messages"])
	before, _ := json.Marshal(rm.Messages)
	same(t, "RequestMessages", RequestMessages(rm.Messages), rm.Out)
	after, _ := json.Marshal(rm.Messages)
	if string(before) != string(after) {
		t.Error("RequestMessages changed its input")
	}
	for _, c := range decode[[]struct {
		Messages []Message
		Vision   *bool
		Out      []Message
	}](t, cases["prune_images"]) {
		PruneImages(c.Messages, c.Vision)
		same(t, "PruneImages", c.Messages, c.Out)
	}
	for _, c := range decode[[]struct {
		Text string
		Out  bool
	}](t, cases["image_refusal"]) {
		if got := IsImageRefusal(c.Text); got != c.Out {
			t.Errorf("IsImageRefusal(%q) = %v", c.Text, got)
		}
	}
}

func TestCompatUsage(t *testing.T) {
	cases := loadCases(t)
	for _, c := range decode[[]struct {
		Model   string
		Seconds float64
		Usage   map[string]any
		Out     UsageEntry
	}](t, cases["usage_entry"]) {
		same(t, "NewUsageEntry", NewUsageEntry(c.Model, c.Seconds, c.Usage), c.Out)
	}
	for _, c := range decode[[]struct {
		Entries []UsageEntry
		Out     map[string]any
	}](t, cases["usage_total"]) {
		same(t, "UsageTotal", UsageTotal(c.Entries), c.Out)
	}
}

func TestCompatMergeCall(t *testing.T) {
	cases := loadCases(t)
	for i, c := range decode[[]struct {
		Deltas []Message
		Out    []Message
	}](t, cases["merge_call"]) {
		calls := map[int]Message{}
		for _, d := range c.Deltas {
			MergeCall(calls, d)
		}
		keys := make([]int, 0, len(calls))
		for k := range calls {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		var got []Message
		for _, k := range keys {
			got = append(got, calls[k])
		}
		same(t, "MergeCall "+string(rune('0'+i)), got, c.Out)
	}
}

func TestCompatModelInfos(t *testing.T) {
	cases := loadCases(t)
	for i, c := range decode[[]struct {
		Payload any
		Out     map[string]struct{ Vision *bool }
	}](t, cases["model_infos"]) {
		server := modelServer(t, c.Payload)
		infos, err := ModelInfos(context.Background(), server, "")
		if err != nil {
			t.Fatal(i, err)
		}
		got := map[string]any{}
		for id, info := range infos {
			got[id] = map[string]any{"vision": info.Vision}
		}
		want := map[string]any{}
		for id, info := range c.Out {
			want[id] = map[string]any{"vision": info.Vision}
		}
		same(t, "ModelInfos", got, want)
	}
}
