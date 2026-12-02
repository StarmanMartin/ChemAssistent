package app

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

// The fixtures are written by go/testdata/compat/make_app.py from app.py's own functions.
type replayFixture struct {
	Replay map[string]struct {
		Messages []agent.Message `json:"messages"`
		Items    [][]any         `json:"items"`
	} `json:"replay"`
	Chunks map[string]struct {
		Spec  [][]any `json:"spec"`
		Count int     `json:"count"`
	} `json:"chunks"`
	Clip []struct {
		Name   string  `json:"name"`
		Text   string  `json:"text"`
		Limit  *int    `json:"limit"`
		Expect *string `json:"expect"`
	} `json:"clip"`
	Links map[string]struct {
		Value json.RawMessage `json:"value"`
		Links [][]string      `json:"links"`
	} `json:"links"`
	Constants map[string]any `json:"constants"`
}

func loadReplayFixture(t *testing.T) replayFixture {
	t.Helper()
	data, err := os.ReadFile("../../testdata/compat/app/replay.json")
	if err != nil {
		t.Fatal(err)
	}
	var f replayFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// itemAsPython is a ReplayItem as app.replay_items gives it: ("user", text, paths, selected),
// ("assistant", text), ("note", text, icon, css).
func itemAsPython(it ReplayItem) []any {
	switch it.Kind {
	case KindUser:
		paths, selected := []any{}, []any{}
		for _, p := range it.Paths {
			paths = append(paths, p)
		}
		for _, s := range it.Selected {
			selected = append(selected, s)
		}
		return []any{"user", it.Text, paths, selected}
	case KindNote:
		return []any{"note", it.Text, it.Icon, it.CSS}
	}
	return []any{"assistant", it.Text}
}

func TestReplayItemsEqualPython(t *testing.T) {
	f := loadReplayFixture(t)
	if len(f.Replay) < 10 {
		t.Fatalf("only %d cases", len(f.Replay))
	}
	for name, c := range f.Replay {
		var got [][]any
		for _, it := range ReplayItems(c.Messages) {
			got = append(got, itemAsPython(it))
		}
		want, _ := json.Marshal(c.Items)
		have, _ := json.Marshal(got)
		if len(c.Items) == 0 {
			want, have = []byte("[]"), []byte("[]")
			if len(got) != 0 {
				t.Errorf("%s: got %s", name, have)
			}
			continue
		}
		if string(want) != string(have) {
			t.Errorf("%s:\n got %s\nwant %s", name, have, want)
		}
	}
}

func TestConstantsEqualPython(t *testing.T) {
	f := loadReplayFixture(t)
	want := map[string]float64{"REPLAY_CHARS": ReplayChars, "REPLAY_ITEMS": ReplayMaxItems,
		"REPLAY_MESSAGE_CHARS": ReplayMessageChars, "MAX_RESULT_TABS": MaxResultTabs}
	for key, value := range want {
		if f.Constants[key] != value {
			t.Errorf("%s = %v in Python, %v here", key, f.Constants[key], value)
		}
	}
	if f.Constants["REPORT_SEPARATOR"] != ReportSeparator {
		t.Errorf("REPORT_SEPARATOR differs")
	}
}

func TestReplayChunkEqualsPython(t *testing.T) {
	f := loadReplayFixture(t)
	for name, c := range f.Chunks {
		var items []ReplayItem
		for _, spec := range c.Spec {
			kind, size := spec[0].(string), int(spec[1].(float64))
			if kind == "note" {
				items = append(items, ReplayItem{Kind: KindNote, Text: "n"})
			} else {
				items = append(items, ReplayItem{Kind: kind, Text: strings.Repeat("x", size)})
			}
		}
		if got := ReplayChunk(items); got != c.Count {
			t.Errorf("%s: chunk %d, Python %d", name, got, c.Count)
		}
	}
}

func TestClipAnswerEqualsPython(t *testing.T) {
	f := loadReplayFixture(t)
	for _, c := range f.Clip {
		limit := 0
		if c.Limit != nil {
			limit = *c.Limit
		}
		got, clipped := ClipAnswer(c.Text, limit)
		switch {
		case c.Expect == nil && clipped:
			t.Errorf("%s/%d: clipped, Python shows it whole", c.Name, limit)
		case c.Expect != nil && (!clipped || got != *c.Expect):
			t.Errorf("%s/%d: got (%d chars, %v), want %d chars", c.Name, limit, len([]rune(got)), clipped, len([]rune(*c.Expect)))
		}
	}
}

func TestResultLinksEqualPython(t *testing.T) {
	f := loadReplayFixture(t)
	for name, c := range f.Links {
		var got [][]string
		for _, l := range ResultLinks(c.Value) {
			got = append(got, []string{l.Text, l.URL})
		}
		if !reflect.DeepEqual(got, c.Links) && !(len(got) == 0 && len(c.Links) == 0) {
			t.Errorf("%s: got %v, want %v", name, got, c.Links)
		}
	}
}

func TestReplayerHandsOutChunksNewestFirst(t *testing.T) {
	var messages []agent.Message
	for i := 0; i < 130; i++ {
		messages = append(messages, agent.Message{"role": "user", "content": "u"}, agent.Message{"role": "assistant", "content": "a"})
	}
	r := NewReplayer(messages)
	if r.Remaining() != 260 {
		t.Fatalf("remaining = %d", r.Remaining())
	}
	first := r.Next()
	if len(first) != ReplayMaxItems || first[len(first)-1].Kind != KindAssistant || r.Remaining() != 200 {
		t.Fatalf("first = %d items, remaining %d", len(first), r.Remaining())
	}
	total := len(first)
	for r.Remaining() > 0 {
		total += len(r.Next())
	}
	if total != 260 || len(r.Next()) != 0 {
		t.Fatalf("total = %d", total)
	}
}

func TestReportSeparatorMatchesHowReportsAreSplit(t *testing.T) {
	text := jobs.ReportHeader + "Job a done\nx" + ReportSeparator + "Job b failed\ny"
	items := ReplayItems([]agent.Message{{"role": "user", "content": text}})
	if len(items) != 2 || items[0].Text != "Job a done" || items[1].Text != "Job b failed" || items[0].Icon != IconJob {
		t.Fatalf("items = %+v", items)
	}
}
