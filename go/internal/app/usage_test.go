package app

import (
	"encoding/json"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
)

func entry(in, out, cached any) agent.UsageEntry {
	return agent.UsageEntry{"input_tokens": in, "output_tokens": out, "cached_tokens": cached, "seconds": 1.0}
}

func TestFormatCount(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1.0k", 3210: "3.2k", 12345: "12.3k", 999_949: "999.9k",
		999_950: "1.0M", 1_234_567: "1.2M", -3: "0"} {
		if got := FormatCount(n); got != want {
			t.Errorf("FormatCount(%d) = %q, want %q", n, got, want)
		}
	}
	if Grouped(3210) != "3,210" || Grouped(12) != "12" || Grouped(1234567) != "1,234,567" {
		t.Error("Grouped")
	}
}

func TestUsageLineAndTooltip(t *testing.T) {
	last, total := UsageTokens(nil, []agent.UsageEntry{entry(int64(9000), int64(700), int64(0)), entry(int64(3210), int64(402), int64(1024))})
	if !last.Known || last.Input != 3210 || last.Cached != 1024 || total.Input != 12210 || total.Output != 1102 {
		t.Fatalf("last %+v total %+v", last, total)
	}
	if got := UsageLine(last, total); got != "last 3.2k/402 · total 12.2k/1.1k" {
		t.Errorf("line %q", got)
	}
	want := "Last request: 3,210 in (1,024 cached) / 402 out — conversation: 12,210 in (1,024 cached) / 1,102 out"
	if got := UsageTooltip(last, total); got != want {
		t.Errorf("tooltip %q", got)
	}
	// Unknown: no usage reported (a CLI agent, a server that sends none) -> no line.
	l, tt := UsageTokens(nil, []agent.UsageEntry{entry(nil, nil, nil)})
	if l.Known || tt.Known || UsageLine(l, tt) != "" || UsageTooltip(l, tt) != "" {
		t.Errorf("unknown: %+v %+v", l, tt)
	}
	if l, tt = UsageTokens(nil, nil); l.Known || tt.Known {
		t.Error("no entries")
	}
}

func TestUsageContinuedConversationAddsTheStoredTotal(t *testing.T) {
	prior := map[string]any{"input_tokens": float64(10000), "output_tokens": json.Number("500"), "cached_tokens": nil}
	last, total := UsageTokens(prior, nil)
	if last.Known || !total.Known || total.Input != 10000 || total.Output != 500 {
		t.Fatalf("%+v %+v", last, total)
	}
	if got := UsageLine(last, total); got != "total 10.0k/500" {
		t.Errorf("line %q", got)
	}
	last, total = UsageTokens(prior, []agent.UsageEntry{entry(int64(2000), int64(100), nil)})
	if total.Input != 12000 || total.Output != 600 || last.Input != 2000 {
		t.Errorf("%+v %+v", last, total)
	}
	saved := SaveableUsage(prior, []agent.UsageEntry{entry(int64(2000), int64(100), nil)})
	if TokensOf(saved).Input != 12000 || saved["requests"].(float64) != 1 {
		t.Errorf("saved %+v", saved)
	}
	if SaveableUsage(nil, []agent.UsageEntry{entry(nil, nil, nil)}) != nil {
		t.Error("nothing known must store nothing")
	}
}

func TestConversationEmitsUsageAndStoresItInTheNotebook(t *testing.T) {
	usage := map[string]any{"prompt_tokens": 120, "completion_tokens": 30, "prompt_tokens_details": map[string]any{"cached_tokens": 50}}
	e := newEnv(t, fakeai.Turn{Content: "Hello.", Usage: usage})
	conv := e.start(StartOptions{Text: "Hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	ev, _ := e.col.waitFor(func(ev Event) bool { _, ok := ev.(UsageChanged); return ok }, 0)
	u := ev.(UsageChanged)
	if !u.Last.Known || u.Last.Input != 120 || u.Last.Output != 30 || u.Last.Cached != 50 || u.Total != u.Last {
		t.Fatalf("%+v", u)
	}
	saved := history.Load(conv.ID())
	if saved == nil || TokensOf(saved.Usage).Input != 120 {
		t.Fatalf("saved usage %+v", saved)
	}
	conv.Close()
	conv.Wait()

	// Continued: the stored total comes at the start, with Last unknown.
	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	again.Begin()
	ev, _ = e.col.waitFor(func(ev Event) bool { _, ok := ev.(UsageChanged); return ok }, 0)
	u = ev.(UsageChanged)
	if u.Last.Known || !u.Total.Known || u.Total.Input != 120 || u.Total.Output != 30 {
		t.Errorf("continued: %+v", u)
	}
}
