package training

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// ExportSummary is what Export did.
type ExportSummary struct {
	Conversations int
	Used          int
	Skipped       map[string]int
	SFT           map[string]int
	Preference    map[string]int
	KTO           map[string]int
	Replacements  int
	Redacted      int
	Files         []string
}

func newCounts() map[string]int {
	return map[string]int{"train": 0, "validation": 0, "test": 0}
}

func sum(counts map[string]int) int {
	total := 0
	for _, n := range counts {
		total += n
	}
	return total
}

// Text is the one-line summary for the user.
func (s *ExportSummary) Text() string {
	parts := []string{fmt.Sprintf("%d of %d conversations used", s.Used, s.Conversations)}
	if len(s.Skipped) > 0 {
		var items []string
		for _, why := range sortedKeys(s.Skipped) {
			items = append(items, fmt.Sprintf("%d %s", s.Skipped[why], why))
		}
		parts = append(parts, "skipped: "+strings.Join(items, ", "))
	}
	parts = append(parts, fmt.Sprintf("sft: %d", sum(s.SFT)), fmt.Sprintf("preference: %d", sum(s.Preference)),
		fmt.Sprintf("kto: %d", sum(s.KTO)), fmt.Sprintf("%d items scrubbed", s.Replacements))
	if s.Redacted > 0 {
		parts = append(parts, fmt.Sprintf("WARNING: %d passwords or tokens found and replaced", s.Redacted))
	}
	return strings.Join(parts, "; ") + "."
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Options of Export. The zero value is Python's default call except for the
// scrubbed folders: Python always scrubs WORKSPACE_DIR and SKILLS_DIR, Go only
// when the caller sets Dirs.Workspace and Dirs.Skills (the app does; G5).
type Options struct {
	// Private holds "url" and "user" of the ELN login (scrubbed).
	Private map[string]string
	// Redact are secrets (tokens, passwords) replaced by <secret>.
	Redact           []string
	Recovery         bool
	IncludeReasoning bool
	// Split are the shares of train/validation/test; nil = 0.8/0.1/0.1.
	Split *[3]float64
	// Checker validates the code of tool calls; nil = NoCheck.
	Checker CodeChecker
	// Dirs are the folders to scrub; empty ones are not used (State defaults to paths.StateDir(), Home to the user's).
	Dirs Dirs
	// Today is the date in the README (default: the local date).
	Today func() string
}

func dump(path string, rows []map[string]any) error {
	var buf bytes.Buffer
	for _, row := range rows {
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// curateSafe runs curate and returns the reason it was skipped ("" = used).
func curateSafe(data map[string]any, o Options, checker CodeChecker, seen map[string]bool) (c curated, reason string) {
	defer func() {
		if r := recover(); r != nil {
			if s, ok := r.(skip); ok {
				reason = string(s)
			} else {
				reason = "error" // one bad record never stops the export
			}
		}
	}()
	c = curate(data, o.Recovery, o.IncludeReasoning, checker)
	key := fingerprint(c.messages)
	if seen[key] {
		return c, "duplicate"
	}
	seen[key] = true
	return c, ""
}

// Export curates all records and writes sft.jsonl, preference.jsonl,
// kto.jsonl, meta.jsonl and README.md into outDir.
func Export(outDir string, o Options) (*ExportSummary, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	split := [3]float64{0.8, 0.1, 0.1}
	if o.Split != nil {
		split = *o.Split
	}
	checker := o.Checker
	if checker == nil {
		checker = NoCheck{}
	}
	dirs := o.Dirs
	if dirs.State == "" {
		dirs.State = paths.StateDir()
	}
	scrubber := NewScrubber(o.Private, o.Redact, dirs)
	summary := &ExportSummary{Skipped: map[string]int{}, SFT: newCounts(), Preference: newCounts(), KTO: newCounts()}
	var sft, preference, kto, metas []map[string]any
	seen := map[string]bool{}
	for _, path := range files() {
		summary.Conversations++
		data := readFile(path)
		if data == nil {
			data = map[string]any{}
		}
		cid, isStr := data["id"].(string)
		if !isStr {
			cid = strings.TrimSuffix(filepath.Base(path), ".json")
		}
		meta, _ := data["meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
		}
		c, reason := curateSafe(data, o, checker, seen)
		if reason != "" {
			summary.Skipped[reason]++
			metas = append(metas, map[string]any{"id": cid, "used": false, "skipped": reason, "meta": Scrub(meta, scrubber)})
			continue
		}
		summary.Used++
		which := SplitOf(cid, split)
		tools, _ := data["tools"].([]any)
		if tools == nil {
			tools = []any{}
		}
		tools = Scrub(tools, scrubber).([]any)
		smeta := Scrub(meta, scrubber)
		metas = append(metas, map[string]any{"id": cid, "used": true, "skipped": nil, "meta": smeta})
		sft = append(sft, map[string]any{"id": cid, "split": which, "messages": Scrub(msgList(c.messages), scrubber),
			"tools": tools, "meta": smeta})
		summary.SFT[which]++
		for _, item := range c.preference {
			row := Scrub(item, scrubber).(map[string]any)
			row["id"], row["split"] = cid, which
			preference = append(preference, row)
			summary.Preference[which]++
		}
		for _, item := range c.kto {
			row := Scrub(item, scrubber).(map[string]any)
			row["id"], row["split"] = cid, which
			kto = append(kto, row)
			summary.KTO[which]++
		}
	}
	summary.Replacements, summary.Redacted = scrubber.Replacements, scrubber.Redacted
	for _, item := range []struct {
		name string
		rows []map[string]any
	}{{"sft", sft}, {"preference", preference}, {"kto", kto}, {"meta", metas}} {
		target := filepath.Join(outDir, item.name+".jsonl")
		if err := dump(target, item.rows); err != nil {
			return summary, err
		}
		summary.Files = append(summary.Files, target)
	}
	today := time.Now().Format("2006-01-02")
	if o.Today != nil {
		today = o.Today()
	}
	readme := filepath.Join(outDir, "README.md")
	if err := os.WriteFile(readme, []byte(readmeText(summary, o.Recovery, o.IncludeReasoning, split, today)), 0o644); err != nil {
		return summary, err
	}
	summary.Files = append(summary.Files, readme)
	return summary, nil
}

func percent(v float64) string { return strconv.FormatFloat(v*100, 'f', 0, 64) + "%" }

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func readmeText(s *ExportSummary, recovery, includeReasoning bool, split [3]float64, today string) string {
	row := func(name string, counts map[string]int) string {
		return fmt.Sprintf("| `%s.jsonl` | %d | %d | %d | %d |", name, sum(counts), counts["train"], counts["validation"], counts["test"])
	}
	skipped := ""
	for _, why := range sortedKeys(s.Skipped) {
		skipped += fmt.Sprintf("- %s: %d\n", why, s.Skipped[why])
	}
	if skipped == "" {
		skipped = "- none\n"
	}
	return fmt.Sprintf(`# ChemAssistent teaching data

Exported %[1]s from %[2]d recorded conversations of the built-in
agent; %[3]d were used.

| file | rows | train | validation | test |
|---|---|---|---|---|
%[4]s
%[5]s
%[6]s

Split by conversation (never within one), from a hash of its id: %[7]s / %[8]s / %[9]s.

Skipped conversations:
%[10]s
## Files

- `+"`sft.jsonl`"+`: one conversation per line, `+"`messages`"+` (system, user, assistant with `+"`tool_calls`"+`,
  `+"`tool`"+`) plus `+"`tools`"+` (OpenAI tool schemas) and `+"`meta`"+`. For TRL `+"`SFTTrainer`"+` (conversational format,
  `+"`assistant_only_loss=True`"+` needs a chat template with generation markers).
- `+"`preference.jsonl`"+`: `+"`prompt`, `chosen`, `rejected`"+` (lists of messages), TRL `+"`DPOTrainer`"+`
  conversational format. `+"`source`"+` is `+"`edited`"+` (the user changed the code before running it: chosen =
  the code that ran) or `+"`fixed`"+` (a failed or rejected call that a later call of the same turn fixed).
- `+"`kto.jsonl`"+`: `+"`prompt`, `completion`, `label`"+` (bool), TRL `+"`KTOTrainer`"+` unpaired format. `+"`source`"+` is
  `+"`run`"+` (a code call: label = it ran successfully) or `+"`rating`"+` (the user's good/bad answer rating).
- `+"`meta.jsonl`"+`: one line per recorded conversation: used or the reason it was skipped, and its metadata.

## Curation

- Only turns up to the last one that ended normally; a turn with an abandoned call, or (default) with a
  rejected or failed call that no later call fixed, ends the conversation before it.
- Failed and rejected calls that a later call of the same tool fixed are removed from the conversation
  (recovery kept in the data: %[11]s).
- Code the user edited before it ran replaces the model's version in the conversation.
- Reasoning content kept: %[12]s. Reminders the app added to tool answers
  are removed.
- Every code call must parse as Python and every tool call needs JSON object arguments.
- Exact duplicates (same first message and code) are dropped.

## Privacy

Removed or replaced: the ELN URL, the login name, secrets (tokens, passwords), e-mail addresses and local
paths (state and workspace folders, home directory). %[13]d replacements were made
(%[14]d of them passwords or tokens).
The ELN data itself (sample and reaction names, structures, values, files) is NOT removed: check the data
before you share it.
`, today, s.Conversations, s.Used, row("sft", s.SFT), row("preference", s.Preference), row("kto", s.KTO),
		percent(split[0]), percent(split[1]), percent(split[2]), skipped,
		yesNo(recovery), yesNo(includeReasoning), s.Replacements, s.Redacted)
}
