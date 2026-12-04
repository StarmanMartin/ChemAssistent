package app

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
)

// usageKeys are the counts that are summed (agent.UsageTotal's keys; a missing or nil count = unknown).
var usageKeys = []string{"input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "cost", "requests", "seconds"}

// usageNumber reads a count of a usage map (int, int64, float64, json.Number); ok is false for nil.
func usageNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// roundTo rounds x to digits decimals (agent.UsageTotal's rounding of cost and seconds).
func roundTo(x float64, digits int) float64 {
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
	if err != nil {
		return x
	}
	return f
}

// TokensOf are the tokens of one usage entry or total map; Known is false when it reports no input and
// no output count.
func TokensOf(m map[string]any) Tokens {
	in, okIn := usageNumber(m["input_tokens"])
	out, okOut := usageNumber(m["output_tokens"])
	cached, _ := usageNumber(m["cached_tokens"])
	if !okIn && !okOut {
		return Tokens{}
	}
	return Tokens{Input: int(in), Output: int(out), Cached: int(cached), Known: true}
}

// MergeUsage is the stored usage of a continued conversation plus the usage of this run: every count
// is summed (a count nobody reported stays nil). prior may be nil.
func MergeUsage(prior map[string]any, entries []agent.UsageEntry) map[string]any {
	now := agent.UsageTotal(entries)
	out := map[string]any{}
	for _, key := range usageKeys {
		a, okA := usageNumber(prior[key])
		b, okB := usageNumber(now[key])
		switch {
		case okA && okB && key == "cost":
			out[key] = roundTo(a+b, 6) // like agent.UsageTotal: no float noise in the stored sum
		case okA && okB && key == "seconds":
			out[key] = roundTo(a+b, 3)
		case okA && okB:
			out[key] = a + b
		case okA:
			out[key] = a
		case okB:
			out[key] = b
		default:
			out[key] = nil
		}
	}
	return out
}

// UsageTokens is what the token line shows: the last request's tokens (unknown without a request or
// when the server reported none) and the conversation's total.
func UsageTokens(prior map[string]any, entries []agent.UsageEntry) (last, total Tokens) {
	if len(entries) > 0 {
		last = TokensOf(entries[len(entries)-1])
	}
	return last, TokensOf(MergeUsage(prior, entries))
}

// SaveableUsage is the usage map stored in the notebook, nil when nothing is known.
func SaveableUsage(prior map[string]any, entries []agent.UsageEntry) map[string]any {
	m := MergeUsage(prior, entries)
	if !TokensOf(m).Known {
		return nil
	}
	return m
}

// FormatCount: plain below 1000, then "3.2k", from a million "1.2M".
func FormatCount(n int) string {
	switch {
	case n < 0:
		return "0"
	case n < 1000:
		return strconv.Itoa(n)
	case n < 999_950:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}

// Grouped writes n with thousands separators ("3,210").
func Grouped(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "0"
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// UsageLine is the token line: "last 3.2k/0.4k · total 12.3k/1.1k" (in/out), "total …" alone before
// the first request of a continued conversation, "" while the total is unknown.
func UsageLine(last, total Tokens) string {
	if !total.Known {
		return ""
	}
	t := "total " + FormatCount(total.Input) + "/" + FormatCount(total.Output)
	if !last.Known {
		return t
	}
	return "last " + FormatCount(last.Input) + "/" + FormatCount(last.Output) + " · " + t
}

func tokensText(t Tokens) string {
	s := Grouped(t.Input) + " in"
	if t.Cached > 0 {
		s += " (" + Grouped(t.Cached) + " cached)"
	}
	return s + " / " + Grouped(t.Output) + " out"
}

// UsageTooltip spells the numbers out: "Last request: 3,210 in (1,024 cached) / 402 out — conversation: …".
func UsageTooltip(last, total Tokens) string {
	var parts []string
	if last.Known {
		parts = append(parts, "Last request: "+tokensText(last))
	}
	if total.Known {
		parts = append(parts, "conversation: "+tokensText(total))
	}
	s := strings.Join(parts, " — ")
	if len(parts) == 1 && total.Known {
		s = "Conversation: " + tokensText(total)
	}
	return s
}

// --- the conversation's hooks -----------------------------------------------------------------------

// agentUsage is the agent's usage entries (an agent without Usage reports none).
func (c *Conversation) agentUsage() []agent.UsageEntry {
	if u, ok := c.agent.(interface{ Usage() []agent.UsageEntry }); ok {
		return u.Usage()
	}
	return nil
}

// usageSnapshot is the usage of the conversation so far as stored in the notebook.
func (c *Conversation) usageSnapshot() map[string]any {
	return SaveableUsage(c.priorUsage, c.agentUsage())
}

// checkUsage emits UsageChanged when the agent has finished another chat completion since the last call.
func (c *Conversation) checkUsage() {
	// Several goroutines call this while subagents run: read and emit in one step, so the events keep the
	// order of the entries.
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	entries := c.agentUsage()
	if len(entries) == c.usageSeen {
		return
	}
	c.usageSeen = len(entries)
	last, total := UsageTokens(c.priorUsage, entries)
	c.emit(UsageChanged{Last: last, Total: total})
}

// emitStoredUsage shows the total a continued conversation had before (once, at its start).
func (c *Conversation) emitStoredUsage() {
	if _, total := UsageTokens(c.priorUsage, nil); total.Known {
		c.emit(UsageChanged{Total: total})
	}
}
