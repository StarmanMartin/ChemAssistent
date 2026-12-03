package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

func lastToolAnswer(e *env) string {
	reqs := e.ai.Requests()
	msgs, _ := reqs[len(reqs)-1]["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i].(map[string]any)
		if m["role"] == "tool" {
			s, _ := m["content"].(string)
			return s
		}
	}
	return ""
}

func TestUserRunsTheCard(t *testing.T) {
	e := newEnv(t, toolTurn("Create a sample", "result = 1"), fakeai.Turn{Content: "Done, sample created."})
	conv := e.start(StartOptions{Text: "Please add a sample"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	card := added.(CardAdded)
	if !card.Present || card.Card.State != StateWaiting || card.Card.Number != 1 || card.Card.Purpose != "Create a sample" ||
		!card.Card.Editable || card.Card.RunLabel != "Run" || card.Card.Language != "python" {
		t.Fatalf("card view = %+v", card)
	}
	if want := "Waiting for your confirmation. Nothing runs before you click Run."; card.Card.Status != want {
		t.Fatalf("status = %q", card.Card.Status)
	}
	if e.runner.runCount() != 0 {
		t.Fatal("ran before the user decided")
	}
	conv.cardList()[0].Run("result = 1")
	e.col.waitFor(isTurnEnded("done"), pos)

	if got := e.runner.runs[0]; got.Code != "result = 1" || got.OriginalCode != "" || got.Target != executor.TargetChemotion {
		t.Fatalf("run = %+v", got)
	}
	answer := lastToolAnswer(e)
	for _, want := range []string{"The code ran successfully.", "Printed output:\nhello", "result = {\n \"id\": 1\n}", "The user sees this output in the result panel."} {
		if !strings.Contains(answer, want) {
			t.Fatalf("answer %q lacks %q", answer, want)
		}
	}
	if e.col.answer() != "Done, sample created." {
		t.Fatalf("answer text = %q", e.col.answer())
	}
	// The card ended "done" with its result; the note names it.
	var last CardView
	for _, ev := range e.col.all() {
		if c, ok := ev.(CardChanged); ok {
			last = c.Card
		}
	}
	if last.State != StateDone || !strings.HasPrefix(last.Status, "Ran in ") || last.Result == nil || !last.Result.OK ||
		string(last.Result.Result) != `{"id": 1}` {
		t.Fatalf("final view = %+v %+v", last, last.Result)
	}
	if !containsText(e.col.noteTexts(), "#1 Create a sample") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	// TurnEnded is emitted from the agent's last event; busy is cleared when the agent's goroutine
	// returns right after it (runTurn), so wait for that instead of checking at once (a CI race).
	for deadline := time.Now().Add(2 * time.Second); conv.Working(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still working")
		}
	}
}

func containsText(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestRejectWithReason(t *testing.T) {
	e := newEnv(t, toolTurn("Delete everything", "x.delete()"), fakeai.Turn{Content: "Understood."})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Reject("  Never delete my samples.  ")
	e.col.waitFor(isTurnEnded("done"), pos)
	if e.runner.runCount() != 0 {
		t.Fatal("rejected code ran")
	}
	if got, want := lastToolAnswer(e), "The user rejected the code; it did not run. Reason: Never delete my samples."; got != want {
		t.Fatalf("answer = %q", got)
	}
	view := conv.cardList()[0].View()
	if view.State != StateFailed || view.Status != "Rejected: Never delete my samples.. The code did not run." {
		t.Fatalf("view = %+v", view)
	}
	record := training.Load(conv.ID())
	if record == nil || len(record.Events) != 1 {
		t.Fatalf("record = %+v", record)
	}
	for _, event := range record.Events {
		if event.Decision != "rejected" || event.RejectReason != "Never delete my samples." || event.Tool != "execute_python" ||
			event.OriginalCode != "x.delete()" {
			t.Fatalf("event = %+v", event)
		}
	}
}

func TestRejectWithoutReason(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Reject("")
	e.col.waitFor(isTurnEnded("done"), pos)
	if got, want := lastToolAnswer(e), "The user rejected the code; it did not run. No reason was given; ask the user what to do instead."; got != want {
		t.Fatalf("answer = %q", got)
	}
}

func TestEditedCodeRuns(t *testing.T) {
	e := newEnv(t, toolTurn("p", "result = 1"), fakeai.Turn{Content: "ok"})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("result = 2")
	e.col.waitFor(isTurnEnded("done"), pos)
	if got := e.runner.runs[0]; got.Code != "result = 2" || got.OriginalCode != "result = 1" {
		t.Fatalf("run = %+v", got)
	}
	if answer := lastToolAnswer(e); !strings.Contains(answer, "The user edited the code before running it. This code ran:\n```python\nresult = 2\n```") {
		t.Fatalf("answer = %q", answer)
	}
	for _, event := range training.Load(conv.ID()).Events {
		if event.Decision != "edited" || event.ExecutedCode != "result = 2" || event.OriginalCode != "result = 1" || event.OK == nil || !*event.OK {
			t.Fatalf("event = %+v", event)
		}
	}
}

func TestEmptyCodeDoesNotRun(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run("  \n ")
	if card.View().State != StateWaiting {
		t.Fatal("ran empty code")
	}
	card.Reject("no")
	e.col.waitFor(isTurnEnded("done"), pos)
}

func TestAutoRunAlways(t *testing.T) {
	e := newEnv(t, toolTurn("Auto", "result = 1"), fakeai.Turn{Content: "ok"})
	e.cfg.AutoRun = "always"
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	view := added.(CardAdded)
	if view.Present || view.Card.Auto != AutoAlways || view.Card.AutoBadge != "auto-run" || view.Card.Editable ||
		view.Card.Status != "Auto-run: this code runs without your confirmation." {
		t.Fatalf("added = %+v", view)
	}
	e.col.waitFor(isTurnEnded("done"), pos)
	if e.runner.runCount() != 1 {
		t.Fatal("did not run")
	}
	if !containsText(e.col.noteTexts(), "#1 Auto · auto-run") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	for _, event := range training.Load(conv.ID()).Events {
		if event.Decision != "auto" || event.AutoMode != "always" {
			t.Fatalf("event = %+v", event)
		}
	}
}

func TestAutoRunReadOnly(t *testing.T) {
	e := newEnv(t, toolTurn("Look", "result = 1"), fakeai.Turn{Content: "ok"},
		toolTurn("Change", "sample.save()"), fakeai.Turn{Content: "ok2"})
	e.cfg.AutoRun = "readonly"
	e.runner.readOnly = func(code string) (bool, string, error) {
		if strings.Contains(code, "save") {
			return false, "it calls .save()", nil
		}
		return true, "", nil
	}
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	if v := added.(CardAdded).Card; v.Auto != AutoReadOnly || v.AutoBadge != "auto · read-only" {
		t.Fatalf("view = %+v", v)
	}
	_, pos = e.col.waitFor(isTurnEnded("done"), pos)

	conv.Send(SendOptions{Text: "now change it"})
	added, pos = e.col.waitFor(isCardAdded, pos)
	v := added.(CardAdded)
	if v.Card.Auto != "" || !v.Present || v.Card.AutoReason != "it calls .save()" ||
		v.Card.Status != "Waiting for your confirmation (auto-run skipped: it calls .save()). Nothing runs before you click Run." {
		t.Fatalf("view = %+v", v)
	}
	conv.cardList()[1].Reject("no")
	e.col.waitFor(isTurnEnded("done"), pos)
}

func TestDecideAuto(t *testing.T) {
	ok := func(ctx context.Context, code string) (bool, string, error) { return true, "", nil }
	bad := func(ctx context.Context, code string) (bool, string, error) { return false, "writes", nil }
	broken := func(ctx context.Context, code string) (bool, string, error) { return false, "", os.ErrClosed }
	ctx := context.Background()
	cases := []struct {
		mode, target string
		hint         bool
		check        ReadOnlyFunc
		auto, reason string
	}{
		{"off", "chemotion", false, ok, "", ""},
		{"always", "chemotion", false, bad, "always", ""},
		{"always", "jupyter", false, bad, "always", ""},
		{"always", "job", false, bad, "always", ""},
		{"readonly", "chemotion", false, ok, "readonly", ""},
		{"readonly", "chemotion", false, bad, "", "writes"},
		{"readonly", "jupyter", false, ok, "", "JupyterLab code is never checked for read-only"},
		{"readonly", "job", false, ok, "", "JupyterLab code is never checked for read-only"},
		{"readonly", "mcp", true, nil, "readonly", ""},
		{"readonly", "mcp", false, nil, "", "the MCP server does not mark this tool read-only"},
		{"always", "mcp", false, nil, "always", ""},
		{"off", "mcp-add", false, nil, "", ""},
		{"readonly", "mcp-add", false, nil, "", "MCP servers are only added or removed with your confirmation"},
		{"always", "mcp-remove", false, nil, "", "MCP servers are only added or removed with your confirmation"},
	}
	for _, c := range cases {
		auto, reason := DecideAuto(ctx, c.mode, c.target, "code", c.hint, c.check)
		if auto != c.auto || reason != c.reason {
			t.Errorf("%s/%s: auto=%q reason=%q, want %q %q", c.mode, c.target, auto, reason, c.auto, c.reason)
		}
	}
	if auto, reason := DecideAuto(ctx, "readonly", "chemotion", "code", false, broken); auto != "" || !strings.Contains(reason, "failed") {
		t.Errorf("a failing check auto-ran: %q %q", auto, reason)
	}
}

func TestJupyterCodeNeverAutoRunsInReadonly(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_jupyter", Arguments: map[string]any{"purpose": "Plot", "code": "1+1"}}}},
		fakeai.Turn{Content: "ok"})
	e.cfg.AutoRun = "readonly"
	e.runner.readOnly = func(string) (bool, string, error) { return true, "", nil }
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	v := added.(CardAdded).Card
	if v.Auto != "" || v.Tag != "JupyterLab" || v.Target != "jupyter" || len(e.runner.checks) != 0 {
		t.Fatalf("view = %+v checks=%v", v, e.runner.checks)
	}
	e.col.waitNote("#1 Plot · JupyterLab")
	conv.cardList()[0].Reject("")
	e.col.waitFor(isTurnEnded("done"), pos)
}

func TestStopWhileTheCardWaits(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"))
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.Cancel()
	e.col.waitFor(isTurnEnded("stopped"), pos)
	card := conv.cardList()[0]
	if v := card.View(); v.State != StateFailed || v.Status != "Not run: the assistant was stopped." || v.Actions {
		t.Fatalf("view = %+v", v)
	}
	if !containsText(e.col.noteTexts(), "Stopped.") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	// The open tool call was answered; a new message works.
	for _, event := range training.Load(conv.ID()).Events {
		if event.Decision != "abandoned" {
			t.Fatalf("event = %+v", event)
		}
	}
	// Run after the stop does nothing.
	card.Run("x")
	if e.runner.runCount() != 0 {
		t.Fatal("ran after the stop")
	}
}

func TestStopWhileAutoRunRuns(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"))
	e.cfg.AutoRun = "always"
	started := make(chan struct{})
	cancelled := make(chan struct{})
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return executor.Failure("interrupted")
	}
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	<-started
	conv.Cancel()
	select {
	case <-cancelled:
	case <-time.After(wait):
		t.Fatal("the auto-run execution was not cancelled")
	}
	e.col.waitFor(isTurnEnded("stopped"), 0)
}

func TestManualRunGoesOnAfterStop(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"))
	release := make(chan struct{})
	started := make(chan struct{})
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return executor.Failure("cancelled by the stop")
		}
		return executor.Result{OK: true}
	}
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run("x")
	<-started
	conv.Cancel()
	e.col.waitFor(isTurnEnded("stopped"), pos)
	if card.View().State != StateRunning {
		t.Fatalf("the user's run was stopped: %+v", card.View())
	}
	close(release)
	deadline := time.Now().Add(wait)
	for card.View().State == StateRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if v := card.View(); v.State != StateDone || !strings.HasSuffix(v.Status, " The assistant had stopped waiting, so it did not get this output.") {
		t.Fatalf("view = %+v", v)
	}
}

func TestCardCancelButton(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	started := make(chan struct{})
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		close(started)
		<-ctx.Done()
		return executor.Failure("The code was interrupted.")
	}
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run("x")
	<-started
	if v := card.View(); !v.Running || v.State != StateRunning || v.Status != "Running…" {
		t.Fatalf("view = %+v", v)
	}
	card.Cancel()
	e.col.waitFor(isTurnEnded("done"), pos)
	if v := card.View(); v.State != StateFailed || !strings.HasPrefix(v.Status, "Failed after ") || v.Running {
		t.Fatalf("view = %+v", v)
	}
	if !strings.Contains(lastToolAnswer(e), "The code failed:\nThe code was interrupted.") {
		t.Fatalf("answer = %q", lastToolAnswer(e))
	}
}

func TestPruneKeepsWaitingCards(t *testing.T) {
	var script []fakeai.Turn
	for i := 0; i < MaxResultTabs+3; i++ {
		script = append(script, toolTurn("p", "x"))
	}
	script = append(script, fakeai.Turn{Content: "end"})
	e := newEnv(t, script...)
	e.cfg.AutoRun = "always"
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	removed := 0
	for _, ev := range e.col.all() {
		if r, ok := ev.(CardRemoved); ok {
			removed++
			if r.Number != removed {
				t.Fatalf("removed %d, want the oldest (%d)", r.Number, removed)
			}
		}
	}
	if removed != 3 || len(conv.cardList()) != MaxResultTabs {
		t.Fatalf("removed %d, %d cards left", removed, len(conv.cardList()))
	}
}

// A tab the user closes no longer counts for the pruning (Python counted the pages on screen); a card
// that still waits cannot be forgotten.
func TestForgetCardDropsAFinishedCardFromThePruningCount(t *testing.T) {
	var script []fakeai.Turn
	for i := 0; i < MaxResultTabs+1; i++ {
		script = append(script, toolTurn("p", "x"))
	}
	script = append(script, fakeai.Turn{Content: "end"})
	e := newEnv(t, script...)
	e.cfg.AutoRun = "always"
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	// MaxResultTabs+1 cards ran: the oldest was pruned, the rest stay
	if n := len(conv.cardList()); n != MaxResultTabs {
		t.Fatalf("%d cards", n)
	}
	first := conv.cardList()[0].Number()
	conv.ForgetCard(first)
	conv.ForgetCard(9999) // unknown: ignored
	if n := len(conv.cardList()); n != MaxResultTabs-1 {
		t.Fatalf("%d cards after forgetting one", n)
	}
	for _, c := range conv.cardList() {
		if c.Number() == first {
			t.Fatal("the forgotten card is still counted")
		}
	}
}

func TestForgetCardKeepsAWaitingCard(t *testing.T) {
	e := newEnv(t, toolTurn("", "x"), fakeai.Turn{Content: "end"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	card := added.(CardAdded)
	// no purpose from the model: Purpose shows the target's default, RawPurpose stays empty (the tab says "#1 Code")
	if card.Card.RawPurpose != "" || card.Card.Purpose == "" {
		t.Fatalf("purpose %q raw %q", card.Card.Purpose, card.Card.RawPurpose)
	}
	conv.ForgetCard(card.Card.Number)
	if n := len(conv.cardList()); n != 1 {
		t.Fatalf("a waiting card must stay: %d", n)
	}
	conv.cardList()[0].Run("x")
	e.col.waitFor(isTurnEnded("done"), pos)
}

func TestRawPurposeIsTheModelsOwn(t *testing.T) {
	e := newEnv(t, toolTurn("Create a sample", "x"), fakeai.Turn{Content: "end"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	added, pos := e.col.waitFor(isCardAdded, 0)
	if got := added.(CardAdded).Card.RawPurpose; got != "Create a sample" {
		t.Fatalf("raw purpose %q", got)
	}
	conv.cardList()[0].Run("x")
	e.col.waitFor(isTurnEnded("done"), pos)
}

func TestErrorNoteHasRetryAndChangeModel(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Status: 503, Message: "model is overloaded"}, fakeai.Turn{Content: "back again"})
	conv := e.start(StartOptions{Text: "hello"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("error"), 0)
	var errNote Note
	for _, n := range e.col.notes() {
		if n.Icon == IconError {
			errNote = n
		}
	}
	if !strings.Contains(errNote.Text, "model is overloaded") || errNote.CSS != CSSError || len(errNote.Actions) != 2 ||
		errNote.Actions[0] != (Action{Label: "Retry", Kind: ActionRetry}) || errNote.Actions[1] != (Action{Label: "Change model…", Kind: ActionModel}) {
		t.Fatalf("note = %+v", errNote)
	}
	conv.Retry()
	e.col.waitFor(isTurnEnded("done"), pos)
	if e.col.answer() != "back again" {
		t.Fatalf("answer = %q", e.col.answer())
	}
	cleared := false
	for _, ev := range e.col.all() {
		_, ok := ev.(ClearActions)
		cleared = cleared || ok
	}
	if !cleared {
		t.Fatal("no ClearActions on retry")
	}
}

func TestSendWhileBusyIsIgnored(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	if conv.Send(SendOptions{Text: "second"}) {
		t.Fatal("a second send was accepted while the agent works")
	}
	conv.cardList()[0].Reject("")
	e.col.waitFor(isTurnEnded("done"), pos)
	if !conv.Send(SendOptions{Text: "third"}) {
		t.Fatal("send after the turn was refused")
	}
}

func TestBusyStatuses(t *testing.T) {
	e := newEnv(t, toolTurn("Plot it", "x"), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Reject("")
	e.col.waitFor(isTurnEnded("done"), pos)
	var statuses []string
	for _, ev := range e.col.all() {
		if b, ok := ev.(Busy); ok {
			statuses = append(statuses, map[bool]string{true: "+", false: "-"}[b.Busy]+b.Status)
		}
	}
	got := strings.Join(statuses, "|")
	for _, want := range []string{"+Working…", "+Waiting for you to confirm or reject the code in the Results panel…", "+Writing…", "-"} {
		if !strings.Contains(got, want) {
			t.Fatalf("statuses %q lack %q", got, want)
		}
	}
	if !strings.HasSuffix(got, "-") {
		t.Fatalf("not idle at the end: %q", got)
	}
}

func TestWindowTitle(t *testing.T) {
	if WindowTitle("") != "ChemAssistent" || WindowTitle("abc") != "ChemAssistent – abc" {
		t.Fatal("title")
	}
	if got := WindowTitle(strings.Repeat("ä", 70)); got != "ChemAssistent – "+strings.Repeat("ä", 60) {
		t.Fatalf("long title = %q", got)
	}
}

func TestEmptyConversationTitleFromFirstMessage(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "hi"}, fakeai.Turn{Content: "again"})
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	if conv.Title() != "" || e.ai.Remaining() != 2 {
		t.Fatalf("an empty conversation sent something: title=%q", conv.Title())
	}
	file := filepath.Join(t.TempDir(), "data.csv")
	if err := os.WriteFile(file, []byte("a,b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv.Send(SendOptions{Attachments: []string{file}})
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	if conv.Title() != "data.csv" {
		t.Fatalf("title = %q", conv.Title())
	}
	titles := 0
	for _, ev := range e.col.all() {
		if tt, ok := ev.(Title); ok && tt.Text == "data.csv" {
			titles++
		}
	}
	if titles != 1 {
		t.Fatalf("title events = %d", titles)
	}
	conv.Send(SendOptions{Text: "more"})
	e.col.waitFor(isTurnEnded("done"), pos)
	if conv.Title() != "data.csv" {
		t.Fatalf("title changed to %q", conv.Title())
	}
	// Nothing sent, nothing saved: only the conversations with a user message are in the history.
	if history.Load(conv.ID()) == nil {
		t.Fatal("not saved")
	}
}

func TestEmptyConversationIsNotSaved(t *testing.T) {
	e := newEnv(t)
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	conv.SaveHistory()
	conv.Close()
	conv.Wait()
	if history.Load(conv.ID()) != nil || history.Count() != 0 {
		t.Fatal("an empty conversation was saved")
	}
}

func TestSelectionAndAttachmentsGoWithTheMessage(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	file := filepath.Join(t.TempDir(), "x.csv")
	if err := os.WriteFile(file, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	selected := []string{`sample API-12 "Benzaldehyde" (sample id 345 in collection "A/B")`}
	conv.Send(SendOptions{Text: "Compare", Attachments: []string{file}, Selected: selected})
	e.col.waitFor(isTurnEnded("done"), 0)
	var user UserMessage
	for _, ev := range e.col.all() {
		if u, ok := ev.(UserMessage); ok {
			user = u
		}
	}
	if user.Text != "Compare" || len(user.Selected) != 1 || len(user.Attachments) != 1 {
		t.Fatalf("user message = %+v", user)
	}
	sent := e.requestsText()
	if !strings.Contains(sent, `Compare\n\nSelected in the Explorer:\n- sample API-12`) || !strings.Contains(sent, "Attached by the user") {
		t.Fatalf("request = %s", sent)
	}
	// What the history holds replays as the typed text, the paths and the selection.
	saved := history.Load(conv.ID())
	var messages []agent.Message
	for _, raw := range saved.Messages {
		var m agent.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, m)
	}
	items := ReplayItems(messages)
	// The attachment is saved by its resolved path (on Windows the long form, where t.TempDir()
	// may give the 8.3 short one).
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Text != "Compare" || len(items[0].Paths) != 1 || items[0].Paths[0] != resolved ||
		len(items[0].Selected) != 1 || items[0].Selected[0] != selected[0] {
		t.Fatalf("items = %+v", items)
	}
}

func TestNoJupyterShowsTheRequiredNoteAndTellsTheModel(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	e.cfg.JupyterURL, e.cfg.JupyterToken = "", ""
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	if conv.HasJupyter() {
		t.Fatal("has Jupyter")
	}
	found := false
	for _, n := range e.col.notes() {
		if n.Text == executor.JupyterRequired && len(n.Actions) == 1 && n.Actions[0].Kind == ActionConfig {
			found = true
		}
	}
	if !found {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	if lastToolAnswer(e) != executor.JupyterRequired || len(conv.cardList()) != 0 {
		t.Fatalf("answer = %q", lastToolAnswer(e))
	}
}

func TestJupyterProblemNote(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	e.cfg.JupyterURL = ""
	base := e.deps.RawConfig
	e.deps.RawConfig = func() *config.RawConfig {
		raw := base()
		raw.Set("jupyter_url", "http://jupyter.test")
		return raw
	}
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	want := "JupyterLab is off for this conversation: Set the JupyterLab token or password in the settings."
	if !containsText(e.col.noteTexts(), want) {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
}
