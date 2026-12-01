package training

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// --- recording ---------------------------------------------------------------

func TestRecordingEnabled(t *testing.T) {
	c := func(on bool, agent string) config.Config { return config.Config{TrainingData: on, Agent: agent} }
	if RecordingEnabled(c(false, "api")) {
		t.Error("off")
	}
	if !RecordingEnabled(c(true, "api")) || !RecordingEnabled(c(true, "gemini")) || !RecordingEnabled(c(true, "")) {
		t.Error("built-in agent")
	}
	if RecordingEnabled(c(true, "claude")) || RecordingEnabled(c(true, "codex")) {
		t.Error("CLI agents never")
	}
}

func TestNewEventAndDecide(t *testing.T) {
	ev := NewEvent("a", "execute_python", "chemotion", "why", "x=1")
	if ev.Decision != "abandoned" || ev.OK != nil || ev.ExecutedCode != "" {
		t.Fatalf("%+v", ev)
	}
	raw, _ := json.Marshal(ev)
	var keys map[string]any
	_ = json.Unmarshal(raw, &keys)
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{"at", "auto_mode", "call_id", "decision", "duration_s", "error", "executed_code", "ok",
		"original_code", "purpose", "reject_reason", "target", "tool"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("keys %v", got)
	}
	ok, dur := false, 1.5
	same, err := Decide(ev, Decision{Decision: "auto", ExecutedCode: "x=1", OK: &ok, Error: strings.Repeat("e", 900), DurationS: &dur, AutoMode: "always"})
	if err != nil || same != ev {
		t.Fatal(err)
	}
	if ev.Decision != "auto" || len(ev.Error) != 500 || ev.AutoMode != "always" {
		t.Errorf("%+v", ev)
	}
	if _, err := Decide(ev, Decision{Decision: "maybe"}); err == nil || err.Error() != "unknown decision 'maybe'" {
		t.Errorf("%v", err)
	}
}

func TestRecordLoadRoundtrip(t *testing.T) {
	stateDir(t)
	rec(t, "abc", msgs(user("x")), recOpt{ratings: map[int]int{3: 1, 5: -1}})
	data := Load("abc")
	if data == nil || !reflect.DeepEqual(data.Ratings, map[int]int{3: 1, 5: -1}) {
		t.Fatalf("%+v", data)
	}
	if data.Version != 1 || data.Messages[0].(map[string]any)["role"] != "system" {
		t.Errorf("%+v", data)
	}
	raw, _ := os.ReadFile(filepath.Join(trainingDir(), "abc.json"))
	var file struct {
		Ratings map[string]int `json:"ratings"`
	}
	_ = json.Unmarshal(raw, &file)
	if !reflect.DeepEqual(file.Ratings, map[string]int{"3": 1, "5": -1}) {
		t.Errorf("%v", file.Ratings)
	}
	if !strings.HasSuffix(string(raw), "}\n") || !strings.Contains(string(raw), "\n  \"version\": 1,") {
		t.Errorf("format: %s", raw[:60])
	}
	if info, _ := os.Stat(filepath.Join(trainingDir(), "abc.json")); info.Mode().Perm() != 0o600 && !isWindows() {
		t.Errorf("mode %v", info.Mode())
	}
	if Load("missing") != nil {
		t.Error("missing")
	}
	_ = os.WriteFile(filepath.Join(trainingDir(), "bad.json"), []byte("{nope"), 0o600)
	if Load("bad") != nil {
		t.Error("bad")
	}
}

func isWindows() bool { return os.PathSeparator == '\\' }

func TestCreatedKept(t *testing.T) {
	stateDir(t)
	rec(t, "abc", nil, recOpt{})
	first := Load("abc")
	rec(t, "abc", msgs(user("more")), recOpt{})
	second := Load("abc")
	if second.Created != first.Created || second.Updated < first.Updated {
		t.Errorf("%v %v", first, second)
	}
	if len(second.Messages) != 2 {
		t.Errorf("%d", len(second.Messages))
	}
}

func TestCountAndClear(t *testing.T) {
	stateDir(t)
	if Count() != 0 || Clear() != 0 {
		t.Fatal("not empty")
	}
	rec(t, "a", nil, recOpt{})
	rec(t, "b", nil, recOpt{})
	_ = os.WriteFile(filepath.Join(trainingDir(), "x.json.tmp"), nil, 0o600)
	if Count() != 2 {
		t.Fatal(Count())
	}
	if Clear() != 2 || Count() != 0 {
		t.Error("clear")
	}
	if _, err := os.Stat(filepath.Join(trainingDir(), "x.json.tmp")); err == nil {
		t.Error("tmp stays")
	}
}

func TestBadID(t *testing.T) {
	stateDir(t)
	for _, id := range []string{"../x", "", ".hidden", "a/b"} {
		err := Record(id, Data{})
		if !errors.Is(err, ErrBadID) {
			t.Errorf("%q: %v", id, err)
		}
	}
}

func TestConversationMeta(t *testing.T) {
	meta := ConversationMeta(MetaInput{Agent: "api", Model: "m2", Models: []string{"m1", "m2", "m1", ""}, AutoRun: "off",
		Jupyter: true, SystemPrompt: "SYS"})
	if !reflect.DeepEqual(meta["models"], []string{"m1", "m2"}) || meta["teacher_model"] != "m2" || meta["jupyter"] != true {
		t.Errorf("%v", meta)
	}
	if len(meta["system_prompt_sha256"].(string)) != 64 || meta["agent"] != "api" || meta["platform"] == "" {
		t.Errorf("%v", meta)
	}
	for _, key := range []string{"app_commit", "chemotionapi", "chemotionapi_commit"} {
		if _, ok := meta[key]; !ok {
			t.Errorf("no %s", key)
		}
	}
}

func TestAppCommit(t *testing.T) {
	tmp := t.TempDir()
	if AppCommit(tmp) != "" {
		t.Error("no git")
	}
	sha := "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0"
	git := filepath.Join(tmp, "r", ".git")
	_ = os.MkdirAll(filepath.Join(git, "refs", "heads"), 0o755)
	_ = os.WriteFile(filepath.Join(git, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(git, "refs", "heads", "main"), []byte(sha+"\n"), 0o644)
	if AppCommit(filepath.Join(tmp, "r")) != sha[:7] {
		t.Error("plain")
	}
	// a worktree: .git is a file, refs live in the common dir
	wt := filepath.Join(tmp, "wt")
	_ = os.MkdirAll(filepath.Join(git, "worktrees", "wt"), 0o755)
	_ = os.WriteFile(filepath.Join(git, "worktrees", "wt", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(git, "worktrees", "wt", "commondir"), []byte("../..\n"), 0o644)
	_ = os.MkdirAll(wt, 0o755)
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(git, "worktrees", "wt")+"\n"), 0o644)
	if AppCommit(wt) != sha[:7] {
		t.Error("worktree")
	}
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("garbage"), 0o644)
	if AppCommit(wt) != "" {
		t.Error("garbage")
	}
	// packed refs
	_ = os.Remove(filepath.Join(git, "refs", "heads", "main"))
	_ = os.WriteFile(filepath.Join(git, "packed-refs"), []byte("# pack-refs\n"+sha+" refs/heads/main\n"), 0o644)
	if AppCommit(filepath.Join(tmp, "r")) != sha[:7] {
		t.Error("packed")
	}
}

// TestAppCommitOfRealCheckoutIsHexOrEmpty: the build's own stamp is "" or 7 characters.
func TestAppCommitOfRealCheckoutIsHexOrEmpty(t *testing.T) {
	if c := BuildCommit(); c != "" && len(c) != 7 {
		t.Errorf("%q", c)
	}
	if c := AppCommit("."); c != "" && len(c) != 7 {
		t.Errorf("%q", c)
	}
}

// --- curation ------------------------------------------------------------------

func TestSimpleExportShapes(t *testing.T) {
	stateDir(t)
	simple(t, "c1", "print(1)")
	summary, out := exportTo(t, Options{})
	if summary.Conversations != 1 || summary.Used != 1 || len(summary.Skipped) != 0 {
		t.Fatalf("%+v", summary)
	}
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	row := rows[0]
	if row["id"] != "c1" || !contains(Splits, row["split"].(string)) {
		t.Errorf("%v", row)
	}
	if !reflect.DeepEqual(roles(row["messages"]), []string{"system", "user", "assistant", "tool", "assistant"}) {
		t.Errorf("%v", roles(row["messages"]))
	}
	if !reflect.DeepEqual(row["tools"], []any{m{"type": "function"}}) || !reflect.DeepEqual(row["meta"], m{"agent": "api"}) {
		t.Errorf("%v", row)
	}
	if sum(summary.SFT) != 1 {
		t.Error("sft count")
	}
	readme, _ := os.ReadFile(filepath.Join(out, "README.md"))
	if !strings.HasPrefix(string(readme), "# ChemAssistent teaching data") {
		t.Error("README")
	}
	meta := readRows(t, filepath.Join(out, "meta.jsonl"))
	if len(meta) != 1 || meta[0]["used"] != true || meta[0]["skipped"] != nil {
		t.Errorf("%v", meta)
	}
	var names []string
	for _, f := range summary.Files {
		names = append(names, filepath.Base(f))
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"README.md", "kto.jsonl", "meta.jsonl", "preference.jsonl", "sft.jsonl"}) {
		t.Errorf("%v", names)
	}
	kto := readRows(t, filepath.Join(out, "kto.jsonl"))
	if len(kto) != 1 || kto[0]["label"] != true || kto[0]["source"] != "run" ||
		kto[0]["completion"].([]any)[0].(map[string]any)["role"] != "assistant" {
		t.Errorf("%v", kto)
	}
	if len(readRows(t, filepath.Join(out, "preference.jsonl"))) != 0 {
		t.Error("preference")
	}
	if !strings.Contains(summary.Text(), "1 of 1") {
		t.Error(summary.Text())
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestUnreadableEmptyAndNoDone(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(trainingDir(), 0o700)
	_ = os.WriteFile(filepath.Join(trainingDir(), "junk.json"), []byte("{nope"), 0o600)
	_ = os.WriteFile(filepath.Join(trainingDir(), "old.json"), []byte(`{"version": 99}`), 0o600)
	rec(t, "empty", nil, recOpt{})
	rec(t, "running", msgs(user("q"), assistant("a")), recOpt{turns: []string{"error"}})
	rec(t, "nooutcome", msgs(user("q")), recOpt{turns: []string{}})
	summary, out := exportTo(t, Options{})
	if summary.Conversations != 5 || summary.Used != 0 ||
		!reflect.DeepEqual(summary.Skipped, map[string]int{"unreadable": 2, "empty": 1, "no_done_turn": 2}) {
		t.Fatalf("%+v", summary)
	}
	metas := map[string]map[string]any{}
	for _, row := range readRows(t, filepath.Join(out, "meta.jsonl")) {
		metas[row["id"].(string)] = row
	}
	if metas["empty"]["skipped"] != "empty" || metas["junk"]["used"] != false {
		t.Errorf("%v", metas)
	}
}

func TestCutAfterLastDoneTurn(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("one"), assistant("a1"), user("two"), assistant("a2"), user("three"), assistant("a3")),
		recOpt{turns: []string{"done", "done", "error"}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if !reflect.DeepEqual(contents(rows[0]["messages"]), []any{"SYS", "one", "a1", "two", "a2"}) {
		t.Errorf("%v", contents(rows[0]["messages"]))
	}
}

func TestCleanupReasoningReminderPrivateKeys(t *testing.T) {
	stateDir(t)
	a1 := assistant("x", call("t1", "print(1)"))
	a1["reasoning_content"], a1["_extra"] = "think", "z"
	a2 := assistant("end")
	a2["reasoning_content"] = "more"
	rec(t, "c", msgs(user("q"), a1, toolMsg("t1", RanText+"\n\n"+LessonReminder),
		m{"role": "user", "content": []any{m{"type": "text", "text": "hi", "_source": m{"a": 1}}}}, a2),
		recOpt{events: []*Event{good("t1", "print(1)")}, turns: []string{"done", "done"}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	dumped, _ := json.Marshal(rows[0]["messages"])
	for _, bad := range []string{"think", "_extra", "_source", LessonReminder} {
		if strings.Contains(string(dumped), bad) {
			t.Errorf("%q stays", bad)
		}
	}
	if rows[0]["messages"].([]any)[3].(map[string]any)["content"] != RanText {
		t.Errorf("%v", rows[0]["messages"].([]any)[3])
	}
	_, out = exportTo(t, Options{IncludeReasoning: true})
	rows = readRows(t, filepath.Join(out, "sft.jsonl"))
	if dumped, _ := json.Marshal(rows[0]["messages"]); !strings.Contains(string(dumped), "think") {
		t.Error("reasoning dropped")
	}
}

func arg(t *testing.T, callMsg any, key string) any {
	t.Helper()
	raw := callMsg.(map[string]any)["function"].(map[string]any)["arguments"].(string)
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	return args[key]
}

func TestEditedCodeIsGold(t *testing.T) {
	stateDir(t)
	note := EditedPrefix + "print(2)\n```"
	rec(t, "c", msgs(user("q"), assistant(nil, call("t1", "print(1)")), toolMsg("t1", note+"\n\n"+RanText), assistant("fin")),
		recOpt{events: []*Event{event("t1", "edited", true, "print(1)", "print(2)", "execute_python")}})
	summary, out := exportTo(t, Options{})
	_ = summary
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	messages := rows[0]["messages"].([]any)
	first := messages[2].(map[string]any)["tool_calls"].([]any)[0]
	if arg(t, first, "code") != "print(2)" || arg(t, first, "purpose") != "p" {
		t.Errorf("%v", first)
	}
	// the arguments string keeps Python's key order and separators
	if raw := first.(map[string]any)["function"].(map[string]any)["arguments"]; raw != `{"purpose": "p", "code": "print(2)"}` {
		t.Errorf("%q", raw)
	}
	if messages[3].(map[string]any)["content"] != RanText {
		t.Errorf("%v", messages[3])
	}
	pairs := readRows(t, filepath.Join(out, "preference.jsonl"))
	if len(pairs) != 1 || pairs[0]["source"] != "edited" {
		t.Fatalf("%v", pairs)
	}
	p := pairs[0]
	if arg(t, p["chosen"].([]any)[0].(map[string]any)["tool_calls"].([]any)[0], "code") != "print(2)" ||
		arg(t, p["rejected"].([]any)[0].(map[string]any)["tool_calls"].([]any)[0], "code") != "print(1)" {
		t.Errorf("%v", p)
	}
	if !reflect.DeepEqual(roles(p["prompt"]), []string{"system", "user"}) || len(p["chosen"].([]any)) != 1 || len(p["rejected"].([]any)) != 1 {
		t.Errorf("%v", p)
	}
	kto := readRows(t, filepath.Join(out, "kto.jsonl"))
	if len(kto) != 1 || kto[0]["label"] != true {
		t.Errorf("%v", kto)
	}
}

func TestEditedButFailedKeepsOriginalCode(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"), assistant(nil, call("t1", "print(1)")),
		toolMsg("t1", EditedPrefix+"1/0\n```\n\n"+FailedText+"\nboom"),
		assistant(nil, call("t2", "print(3)")), toolMsg("t2"), assistant("fin")),
		recOpt{events: []*Event{event("t1", "edited", false, "print(1)", "1/0", "execute_python"), good("t2", "print(3)")}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	// the failed call was fixed later in the turn: removed
	if !reflect.DeepEqual(roles(rows[0]["messages"]), []string{"system", "user", "assistant", "tool", "assistant"}) {
		t.Errorf("%v", roles(rows[0]["messages"]))
	}
	if dumped, _ := json.Marshal(rows[0]["messages"]); !strings.Contains(string(dumped), "print(3)") {
		t.Error("print(3)")
	}
}

func TestFailedThenFixedIsRemovedAndPaired(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"),
		assistant(nil, call("t1", "bad = 1")), toolMsg("t1", FailedText+"\nNameError"),
		assistant(nil, call("t2", "good = 1")), toolMsg("t2", RanText+"\n\n"+LessonReminder),
		assistant("ok")),
		recOpt{events: []*Event{event("t1", "run", false, "bad = 1", "", "execute_python"), good("t2", "good = 1")}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if !reflect.DeepEqual(roles(rows[0]["messages"]), []string{"system", "user", "assistant", "tool", "assistant"}) {
		t.Errorf("%v", roles(rows[0]["messages"]))
	}
	if dumped, _ := json.Marshal(rows[0]["messages"]); strings.Contains(string(dumped), "bad = 1") {
		t.Error("bad = 1 stays")
	}
	if rows[0]["messages"].([]any)[2].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["id"] != "t2" {
		t.Error("t2")
	}
	pairs := readRows(t, filepath.Join(out, "preference.jsonl"))
	if len(pairs) != 1 || pairs[0]["source"] != "fixed" || !reflect.DeepEqual(roles(pairs[0]["prompt"]), []string{"system", "user"}) {
		t.Fatalf("%v", pairs)
	}
	id := func(x any) any {
		return x.([]any)[0].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["id"]
	}
	if id(pairs[0]["chosen"]) != "t2" || id(pairs[0]["rejected"]) != "t1" {
		t.Errorf("%v", pairs[0])
	}
	var labels []string
	for _, r := range readRows(t, filepath.Join(out, "kto.jsonl")) {
		labels = append(labels, r["source"].(string)+":"+map[bool]string{true: "T", false: "F"}[r["label"].(bool)])
	}
	sort.Strings(labels)
	if !reflect.DeepEqual(labels, []string{"run:F", "run:T"}) {
		t.Errorf("%v", labels)
	}
}

func TestRejectedThenOkRemovesButKeepsTextOfMessage(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"),
		assistant("two", call("t1", "a = 1"), call("t2", "b = 2")),
		toolMsg("t1", "The user rejected"), toolMsg("t2"), assistant(nil, call("t3", "a = 1")), toolMsg("t3"),
		assistant("ok")),
		recOpt{events: []*Event{event("t1", "rejected", true, "a = 1", "", "execute_python"), good("t2", "b = 2"), good("t3", "a = 1")}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	messages := rows[0]["messages"].([]any)
	first := messages[2].(map[string]any)
	calls := first["tool_calls"].([]any)
	if len(calls) != 1 || calls[0].(map[string]any)["id"] != "t2" || first["content"] != "two" {
		t.Errorf("%v", first)
	}
	var toolIDs []any
	for _, x := range messages {
		if x.(map[string]any)["role"] == "tool" {
			toolIDs = append(toolIDs, x.(map[string]any)["tool_call_id"])
		}
	}
	if !reflect.DeepEqual(toolIDs, []any{"t2", "t3"}) {
		t.Errorf("%v", toolIDs)
	}
}

func TestRecoveryKeepsFailures(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"),
		assistant(nil, call("t1", "bad = 1")), toolMsg("t1", FailedText), assistant(nil, call("t2", "good = 1")),
		toolMsg("t2"), assistant("ok")),
		recOpt{events: []*Event{event("t1", "run", false, "bad = 1", "", "execute_python"), good("t2", "good = 1")}})
	_, out := exportTo(t, Options{Recovery: true})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if len(rows[0]["messages"].([]any)) != 7 {
		t.Errorf("%d", len(rows[0]["messages"].([]any)))
	}
}

func TestUnresolvedFailureCutsTurn(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("one"), assistant("a1"), user("two"), assistant(nil, call("t1", "x = 1")),
		toolMsg("t1", FailedText), assistant("giving up")),
		recOpt{events: []*Event{event("t1", "run", false, "x = 1", "", "execute_python")}, turns: []string{"done", "done"}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if !reflect.DeepEqual(contents(rows[0]["messages"]), []any{"SYS", "one", "a1"}) {
		t.Errorf("%v", contents(rows[0]["messages"]))
	}
	// nothing left
	Clear()
	rec(t, "d", msgs(user("two"), assistant(nil, call("t1", "x = 1")), toolMsg("t1", FailedText)),
		recOpt{events: []*Event{event("t1", "rejected", false, "x = 1", "", "execute_python")}})
	summary, _ := exportTo(t, Options{})
	if !reflect.DeepEqual(summary.Skipped, map[string]int{"unresolved_failure": 1}) {
		t.Errorf("%v", summary.Skipped)
	}
	summary, _ = exportTo(t, Options{Recovery: true})
	if summary.Used != 1 {
		t.Errorf("%+v", summary)
	}
}

func TestFailureOfOtherToolDoesNotResolve(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"), assistant(nil, call("t1", "x = 1")), toolMsg("t1", FailedText),
		assistant(nil, call("t2", "y = 1", "execute_jupyter")), toolMsg("t2"), assistant("z")),
		recOpt{events: []*Event{event("t1", "run", false, "x = 1", "", "execute_python"),
			event("t2", "run", true, "y = 1", "", "execute_jupyter")}})
	summary, _ := exportTo(t, Options{})
	if !reflect.DeepEqual(summary.Skipped, map[string]int{"unresolved_failure": 1}) {
		t.Errorf("%v", summary.Skipped)
	}
}

func TestAbandonedCutsEvenWithRecovery(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("one"), assistant("a1"), user("two"), assistant(nil, call("t1", "x = 1")), toolMsg("t1", "stopped"),
		assistant("end")),
		recOpt{events: []*Event{event("t1", "abandoned", true, "x = 1", "", "execute_python")}, turns: []string{"done", "done"}})
	_, out := exportTo(t, Options{Recovery: true})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if len(rows[0]["messages"].([]any)) != 3 {
		t.Errorf("%v", rows[0]["messages"])
	}
}

func TestFormatChecks(t *testing.T) {
	stateDir(t)
	badArgs := func(raw string) m {
		return m{"id": "t1", "type": "function", "function": m{"name": "read_file", "arguments": raw}}
	}
	rec(t, "syntax", msgs(user("q"), assistant(nil, call("t1", "def (:")), toolMsg("t1"), assistant("x")),
		recOpt{events: []*Event{good("t1", "def (:")}})
	rec(t, "args", msgs(user("q"), assistant(nil, badArgs("{oops")), toolMsg("t1"), assistant("x")), recOpt{})
	rec(t, "list", msgs(user("q"), assistant(nil, badArgs("[1]")), toolMsg("t1"), assistant("x")), recOpt{})
	rec(t, "magic", msgs(user("q"), assistant(nil, call("t1", "%matplotlib inline\nx = 1", "execute_jupyter")), toolMsg("t1"),
		assistant("x")), recOpt{events: []*Event{event("t1", "run", true, "x", "", "execute_jupyter")}})
	summary, _ := exportTo(t, Options{})
	if !reflect.DeepEqual(summary.Skipped, map[string]int{"format": 3}) || summary.Used != 1 {
		t.Errorf("%+v", summary)
	}
}

// TestFormatCheckSeesMagicBlanked: the checker gets "pass" for IPython magics
// and shell lines outside execute_python (not for execute_python).
func TestFormatCheckSeesMagicBlanked(t *testing.T) {
	var seen []string
	checker := CheckerFunc(func(code string) error { seen = append(seen, code); return nil })
	if !looksPython("%matplotlib inline\n  !ls\nx = 1", "execute_jupyter", checker) ||
		!looksPython("%x", "execute_python", checker) {
		t.Fatal("rejected")
	}
	if seen[0] != "pass\npass\nx = 1" || seen[1] != "%x" {
		t.Errorf("%q", seen)
	}
}

func TestDuplicates(t *testing.T) {
	stateDir(t)
	simple(t, "a", "print(1)")
	simple(t, "b", "print(1)")
	for _, cid := range []string{"a", "b"} { // same first message and code
		data := Load(cid)
		data.Messages[1].(map[string]any)["content"] = "same"
		if err := Record(cid, Data{Messages: data.Messages, Tools: []any{}, Events: data.Events, Turns: data.Turns}); err != nil {
			t.Fatal(err)
		}
	}
	simple(t, "c", "print(9)")
	summary, _ := exportTo(t, Options{})
	if !reflect.DeepEqual(summary.Skipped, map[string]int{"duplicate": 1}) || summary.Used != 2 {
		t.Errorf("%+v", summary)
	}
}

func TestRatingsBecomeKtoRows(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"), assistant("good one"), user("q2"), assistant("bad one"), user("q3"), assistant("cut")),
		recOpt{ratings: map[int]int{2: 1, 4: -1, 6: 1}, turns: []string{"done", "done", "error"}})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "kto.jsonl"))
	type r struct {
		source  string
		label   bool
		content any
	}
	var got []r
	for _, row := range rows {
		got = append(got, r{row["source"].(string), row["label"].(bool), row["completion"].([]any)[0].(map[string]any)["content"]})
	}
	if !reflect.DeepEqual(got, []r{{"rating", true, "good one"}, {"rating", false, "bad one"}}) {
		t.Errorf("%v", got)
	}
	if !reflect.DeepEqual(roles(rows[0]["prompt"]), []string{"system", "user"}) || !reflect.DeepEqual(rows[0]["tools"], []any{m{"type": "function"}}) {
		t.Errorf("%v", rows[0])
	}
}

func TestRejectedWithoutFixInRecoveryIsFalseLabel(t *testing.T) {
	stateDir(t)
	rec(t, "c", msgs(user("q"), assistant(nil, call("t1", "x = 1")), toolMsg("t1", "rejected"), assistant("ok")),
		recOpt{events: []*Event{event("t1", "rejected", true, "x = 1", "", "execute_python")}})
	_, out := exportTo(t, Options{Recovery: true})
	rows := readRows(t, filepath.Join(out, "kto.jsonl"))
	if len(rows) != 1 || rows[0]["label"] != false || rows[0]["source"] != "run" {
		t.Errorf("%v", rows)
	}
}

func TestSplitStableAndWholeConversations(t *testing.T) {
	stateDir(t)
	for n := 0; n < 30; n++ {
		simple(t, "conv"+itoa(n), "print("+itoa(n)+")")
	}
	s1, out := exportTo(t, Options{})
	first := map[string]any{}
	for _, r := range readRows(t, filepath.Join(out, "sft.jsonl")) {
		first[r["id"].(string)] = r["split"]
	}
	_, out = exportTo(t, Options{})
	second := map[string]any{}
	for _, r := range readRows(t, filepath.Join(out, "sft.jsonl")) {
		second[r["id"].(string)] = r["split"]
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("not stable")
	}
	seen := map[any]bool{}
	for _, v := range first {
		seen[v] = true
	}
	if len(seen) != 3 || sum(s1.SFT) != 30 || s1.SFT["train"] <= s1.SFT["test"] {
		t.Errorf("%v %v", seen, s1.SFT)
	}
	kto := map[string]any{}
	for _, r := range readRows(t, filepath.Join(out, "kto.jsonl")) {
		kto[r["id"].(string)] = r["split"]
	}
	if !reflect.DeepEqual(kto, first) {
		t.Error("kto splits differ")
	}
	if SplitOf("x", [3]float64{1, 0, 0}) != "train" || SplitOf("x", [3]float64{0, 0, 1}) != "test" {
		t.Error("extremes")
	}
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Join([]string{string(rune('0' + n/10)), string(rune('0' + n%10))}, ""))
}

func TestExportNeverRaisesForABadRecord(t *testing.T) {
	stateDir(t)
	simple(t, "ok", "print(1)")
	_ = os.WriteFile(filepath.Join(trainingDir(), "weird.json"), []byte(
		`{"version": 1, "messages": [{"role": "user", "content": 5}, "str"], "turns": [{"outcome": "done"}]}`), 0o600)
	_ = os.WriteFile(filepath.Join(trainingDir(), "weird2.json"), []byte(
		`{"version": 1, "messages": [{"role": "user", "content": "q"}, {"role": "assistant", "tool_calls": [5]}],
		 "turns": [{"outcome": "done"}], "events": []}`), 0o600)
	summary, _ := exportTo(t, Options{})
	if summary.Used < 1 || summary.Conversations != 3 {
		t.Errorf("%+v", summary)
	}
}

// --- scrubbing -----------------------------------------------------------------

func TestScrub(t *testing.T) {
	tmp := t.TempDir()
	dirs := Dirs{State: tmp + "/state", Workspace: tmp + "/app/workspace", Skills: tmp + "/app/skills", Home: tmp + "/home"}
	s := NewScrubber(map[string]string{"url": "https://eln.kit.edu/", "user": "martin"}, []string{"s3cr3tTOKEN", "ab"}, dirs)
	text := "login martin at https://eln.kit.edu/api and eln.kit.edu, mail a.b@kit.edu," +
		" token s3cr3tTOKEN, file " + dirs.State + "/exchange/x.png, " + dirs.Workspace + "/y," +
		" " + dirs.Skills + "/z, " + dirs.Home + "/doc, martinez"
	value := m{"k martin": []any{text, 5, nil}}
	out := Scrub(value, s).(map[string]any)
	if len(out) != 1 {
		t.Fatal("keys")
	}
	list := out["k martin"].([]any)
	want := "login <user> at https://eln.example.org/api and eln.example.org, mail <email>," +
		" token <secret>, file <state>/exchange/x.png, <workspace>/y, <skills>/z, ~/doc, martinez"
	if list[0] != want {
		t.Errorf("%q", list[0])
	}
	if list[1] != 5 || list[2] != nil {
		t.Errorf("%v", list)
	}
	if s.Redacted != 1 || s.Replacements != 9 {
		t.Errorf("%d %d", s.Redacted, s.Replacements)
	}
	if !strings.HasPrefix(value["k martin"].([]any)[0].(string), "login martin") {
		t.Error("original changed")
	}
}

func TestScrubUserWordBoundaries(t *testing.T) {
	s := NewScrubber(map[string]string{"user": "ann"}, nil, Dirs{Home: "/nohome"})
	got := s.Text("ann annabel ann_ ann. Ann xann anné (ann)")
	if got != "<user> annabel ann_ <user>. Ann xann anné (<user>)" {
		t.Errorf("%q", got)
	}
}

func TestExportScrubsEverythingAndCounts(t *testing.T) {
	root := stateDir(t)
	token := "tok-123456"
	rec(t, "c", msgs(user("use https://eln.kit.edu as martin ("+token+")"),
		assistant(nil, call("t1", "print('"+root+"/home/x')")), toolMsg("t1", root+"/state/y "+token), assistant("done")),
		recOpt{events: []*Event{good("t1", "print('x')")}, meta: m{"agent": "api", "who": "martin@kit.edu"}})
	summary, out := exportTo(t, Options{Private: map[string]string{"url": "https://eln.kit.edu", "user": "martin"}, Redact: []string{token}})
	for _, name := range []string{"sft", "preference", "kto", "meta"} {
		raw, _ := os.ReadFile(filepath.Join(out, name+".jsonl"))
		for _, bad := range []string{token, "eln.kit.edu", "martin", root} {
			if strings.Contains(string(raw), bad) {
				t.Errorf("%s: %q", name, bad)
			}
		}
	}
	if summary.Redacted < 2 || summary.Replacements < 6 || !strings.Contains(summary.Text(), "WARNING") {
		t.Errorf("%+v %s", summary, summary.Text())
	}
	if raw, _ := os.ReadFile(filepath.Join(out, "sft.jsonl")); !strings.Contains(string(raw), "<user>") {
		t.Error("<user>")
	}
}

func TestNoPrivateGivenStillScrubsEmailAndPaths(t *testing.T) {
	root := stateDir(t)
	rec(t, "c", msgs(user("mail x@y.org "+root+"/home/f"), assistant("a")), recOpt{})
	_, out := exportTo(t, Options{})
	rows := readRows(t, filepath.Join(out, "sft.jsonl"))
	if rows[0]["messages"].([]any)[1].(map[string]any)["content"] != "mail <email> ~/f" {
		t.Errorf("%v", rows[0]["messages"])
	}
}

func TestExportOverwrites(t *testing.T) {
	stateDir(t)
	simple(t, "a", "print(1)")
	exportTo(t, Options{})
	Clear()
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Export(out, Options{}); err != nil {
		t.Fatal(err)
	}
	summary, out2 := exportTo(t, Options{})
	_ = out2
	if summary.Used != 0 {
		t.Errorf("%+v", summary)
	}
	if raw, err := os.ReadFile(filepath.Join(out, "sft.jsonl")); err != nil || len(raw) != 0 {
		t.Errorf("%q %v", raw, err)
	}
	// a second export into the same folder replaces the files
	simple(t, "b", "print(2)")
	if _, err := Export(out, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(readRows(t, filepath.Join(out, "sft.jsonl"))) != 1 {
		t.Error("not replaced")
	}
	if _, err := Export(out, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(readRows(t, filepath.Join(out, "sft.jsonl"))) != 1 {
		t.Error("not replaced twice")
	}
}

func TestPyDumpsAndEscapes(t *testing.T) {
	obj, err := parseOrdered(`{"z": 1, "a": ["é", "\u0001\n\"\\"], "n": null, "b": true, "f": 1.50}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := pyDumps(obj); got != `{"z": 1, "a": ["é", "\u0001\n\"\\"], "n": null, "b": true, "f": 1.50}` {
		t.Errorf("%s", got)
	}
	lines := pySplitLines("a\r\nb\rc\n\nd e")
	if !reflect.DeepEqual(lines, []string{"a", "b", "c", "", "d", "e"}) {
		t.Errorf("%q", lines)
	}
}
