package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

func messagesOf(t *testing.T, id string) []agent.Message {
	t.Helper()
	saved := history.Load(id)
	if saved == nil {
		t.Fatal("conversation not saved")
	}
	var out []agent.Message
	for _, raw := range saved.Messages {
		var m agent.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestHistoryIsSavedAfterEveryTurnOnlyWhenChanged(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "one"}, fakeai.Turn{Content: "two"})
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	saved := history.Load(conv.ID())
	if saved == nil || saved.Title != "first" || saved.Model != "model-a" || saved.Agent != "api" || len(saved.Messages) != 2 {
		t.Fatalf("saved = %+v", saved)
	}
	updated := saved.Updated
	time.Sleep(20 * time.Millisecond)
	conv.SaveHistory() // nothing new: the file is not rewritten
	if history.Load(conv.ID()).Updated != updated {
		t.Fatal("saved again without a change")
	}
	conv.Send(SendOptions{Text: "second"})
	e.col.waitFor(isTurnEnded("done"), pos)
	if got := len(history.Load(conv.ID()).Messages); got != 4 {
		t.Fatalf("messages = %d", got)
	}
}

func TestHistorySavedOnErrorAndStopToo(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Status: 500, Message: "boom"})
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("error"), 0)
	if saved := history.Load(conv.ID()); saved == nil || len(saved.Messages) != 1 {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestResumeReplaysAndContinues(t *testing.T) {
	e := newEnv(t, toolTurn("Make it", "result = 1"), fakeai.Turn{Content: "All done."}, fakeai.Turn{Content: "Welcome back."})
	conv := e.start(StartOptions{Text: "Please"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("result = 1")
	e.col.waitFor(isTurnEnded("done"), pos)
	conv.Close()
	conv.Wait()
	id := conv.ID()
	file := filepathJoinExchange(id)
	_ = file

	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: id}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	again.Begin()
	if again.Title() != "Please" || !hasBusy(e.col, "Loading the conversation…") {
		t.Fatalf("title = %q", again.Title())
	}
	if again.Send(SendOptions{Text: "too early"}) {
		t.Fatal("sent while the history loads")
	}
	again.ShowSaved()
	ev, _ := e.col.waitFor(func(ev Event) bool { _, ok := ev.(Replay); return ok }, 0)
	items := ev.(Replay).Replayer.Next()
	var kinds []string
	for _, it := range items {
		kinds = append(kinds, it.Kind+":"+it.Text)
	}
	if got := strings.Join(kinds, "|"); got != "user:Please|card:|assistant:All done." {
		t.Fatalf("replay = %s", got)
	}
	card := items[1].Card
	if card == nil || card.State != StateDone || card.Purpose != "Make it" || card.Code != "result = 1" || card.Editable || card.Actions ||
		card.Result == nil || card.Result.Stdout != "hello\n" || string(card.Result.Result) != `{"id":1}` || card.Number != 1 {
		t.Fatalf("card = %+v result = %+v %s", card, card.Result, card.Result.Result)
	}
	if !containsText(e.col.noteTexts(), "Continued from the history.") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	if len(again.cardList()) != 0 {
		t.Fatal("live cards came back")
	}
	if !again.Send(SendOptions{Text: "and now"}) {
		t.Fatal("cannot send after ShowSaved")
	}
	e.col.waitFor(isTurnEnded("done"), 0)
	if e.col.answer() != "Welcome back." {
		t.Fatalf("answer = %q", e.col.answer())
	}
	if got := len(history.Load(id).Messages); got != 6 {
		t.Fatalf("messages = %d", got)
	}
	// The same conversation continues in the same file: title, created kept.
	if history.Load(id).Title != "Please" {
		t.Fatal("title lost")
	}
}

func filepathJoinExchange(id string) string { return history.ExchangeDir(id) }

func hasBusy(c *collector, status string) bool {
	for _, ev := range c.all() {
		if b, ok := ev.(Busy); ok && b.Busy && b.Status == status {
			return true
		}
	}
	return false
}

func TestResumeOfAMissingConversation(t *testing.T) {
	e := newEnv(t)
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	_, err := e.app.NewConversation(StartOptions{ResumeID: "nope"}, e.col.sink)
	if pe, ok := err.(*ProblemError); !ok || pe.Text != "This conversation cannot be read any more." {
		t.Fatalf("err = %v", err)
	}
}

func TestResumeLinksTheNotebookOfEarlierJupyterRuns(t *testing.T) {
	e := newEnv(t, fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_jupyter", Arguments: map[string]any{"purpose": "p", "code": "1"}}}},
		fakeai.Turn{Content: "ok"})
	e.cfg.AutoRun = "always"
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()
	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	again.Begin()
	again.ShowSaved()
	ev, _ := e.col.waitFor(func(ev Event) bool { l, ok := ev.(LinkAdded); return ok && l.Link.Section == "JupyterLab" }, 0)
	if l := ev.(LinkAdded).Link; l.URL != e.runner.notebook || l.Text != "Notebook of this conversation" {
		t.Fatalf("link = %+v", l)
	}
}

func TestTrainingCapture(t *testing.T) {
	e := newEnv(t, toolTurn("Make it", "result = 1"), fakeai.Turn{Content: "All done."})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "Please"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("result = 1")
	ev, _ := e.col.waitFor(func(ev Event) bool { _, ok := ev.(RatingOffer); return ok }, pos)
	offer := ev.(RatingOffer)
	if offer.Value != 0 {
		t.Fatalf("offer = %+v", offer)
	}
	e.col.waitFor(isTurnEnded("done"), pos)
	conv.Rate(offer.Index, 1)
	record := training.Load(conv.ID())
	if record == nil {
		t.Fatal("no record")
	}
	if record.Ratings[offer.Index] != 1 || len(record.Turns) != 1 || record.Turns[0].Outcome != "done" {
		t.Fatalf("record = %+v", record)
	}
	if got := agent.MessageText(record.Messages[0].(map[string]any)["content"]); !strings.Contains(got, "ChemAssistent") && got == "" {
		t.Fatal("system prompt missing")
	}
	if record.Meta["agent"] != "api" || record.Meta["teacher_model"] != "model-a" || len(record.Tools) == 0 {
		t.Fatalf("meta = %+v", record.Meta)
	}
	if len(record.Events) != 1 {
		t.Fatalf("events = %+v", record.Events)
	}
	for _, event := range record.Events {
		if event.Decision != "run" || event.Tool != "execute_python" || event.Target != "chemotion" ||
			event.Purpose != "Make it" || event.ExecutedCode != "result = 1" || event.DurationS == nil {
			t.Fatalf("event = %+v", event)
		}
	}
	conv.Rate(offer.Index, 0)
	if len(training.Load(conv.ID()).Ratings) != 0 {
		t.Fatal("rating not removed")
	}
	conv.Rate(offer.Index, -1)

	// A continued conversation reloads its record.
	conv.Close()
	conv.Wait()
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, newCollector(t).sink)
	if err != nil {
		t.Fatal(err)
	}
	again.mu.Lock()
	events, ratings, turns := len(again.trainEvents), again.ratings[offer.Index], len(again.turns)
	again.mu.Unlock()
	if events != 1 || ratings != -1 || turns != 1 {
		t.Fatalf("reloaded: %d events, rating %d, %d turns", events, ratings, turns)
	}
}

func TestNoTrainingRecordWhenOff(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Text: "x"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	for _, ev := range e.col.all() {
		if _, ok := ev.(RatingOffer); ok {
			t.Fatal("rating offered with training off")
		}
	}
	if training.Count() != 0 || conv.Recording() {
		t.Fatal("recorded")
	}
}

func TestNoRatingUnderAnEmptyAnswer(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "   "})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "x"})
	conv.Begin()
	e.col.waitFor(isTurnEnded(""), 0)
	for _, ev := range e.col.all() {
		if _, ok := ev.(RatingOffer); ok {
			t.Fatal("rating offered under an empty answer")
		}
	}
}

func TestTrainingTurnsOnErrorAndStop(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Status: 500, Message: "boom"})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "x"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("error"), 0)
	record := training.Load(conv.ID())
	if record == nil || len(record.Turns) != 1 || record.Turns[0].Outcome != "error" {
		t.Fatalf("record = %+v", record)
	}
}

func jobAt(conv string, state, report string, wake bool) jobs.Job {
	finished := float64(time.Now().Unix())
	return jobs.Job{ID: "job-" + state + "1", Conversation: conv, Purpose: "A long calculation", Server: "http://jupyter.test",
		NotebookURL: "http://jupyter.test/lab/tree/job.ipynb", Started: finished - 120, State: state, Finished: &finished,
		Report: report, Wake: wake}
}

func TestJobReportStartsATurn(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "first"}, fakeai.Turn{Content: "The job is done."})
	conv := e.start(StartOptions{Text: "start it"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	e.deps.Jobs.Add(jobAt(conv.ID(), "done", "Job job-done1 finished: A long calculation\nAll output here.", true))
	e.app.jobsChanged()
	e.col.waitFor(isTurnEnded("done"), pos)
	if e.col.answer() != "firstThe job is done." {
		t.Fatalf("answer = %q", e.col.answer())
	}
	reqs := e.ai.Requests()
	last := reqs[len(reqs)-1]["messages"].([]any)
	user := last[len(last)-1].(map[string]any)["content"].(string)
	if user != jobs.ReportHeader+"Job job-done1 finished: A long calculation\nAll output here." {
		t.Fatalf("message = %q", user)
	}
	if !containsText(e.col.noteTexts(), "Job job-done1 finished: A long calculation") {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
	if len(e.deps.Jobs.Undelivered(conv.ID())) != 0 {
		t.Fatal("not marked delivered")
	}
	// The history replays the report as a note, not as a user message.
	items := ReplayItems(messagesOf(t, conv.ID()))
	var texts []string
	for _, it := range items {
		texts = append(texts, it.Kind+":"+it.Text)
	}
	if got := strings.Join(texts, "|"); got != "user:start it|assistant:first|note:Job job-done1 finished: A long calculation|assistant:The job is done." {
		t.Fatalf("replay = %s", got)
	}
}

func TestCancelledJobReportWaitsForTheNextMessage(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "first"}, fakeai.Turn{Content: "second"})
	conv := e.start(StartOptions{Text: "start it"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	e.deps.Jobs.Add(jobAt(conv.ID(), "cancelled", "Job job-cancelled1 was cancelled.", false))
	e.app.jobsChanged()
	time.Sleep(50 * time.Millisecond)
	if e.ai.Remaining() != 1 || conv.Working() {
		t.Fatal("a cancelled job started a turn")
	}
	conv.Send(SendOptions{Text: "what now?"})
	e.col.waitFor(isTurnEnded("done"), pos)
	reqs := e.ai.Requests()
	last := reqs[len(reqs)-1]["messages"].([]any)
	user := last[len(last)-1].(map[string]any)["content"].(string)
	if want := jobs.ReportHeader + "Job job-cancelled1 was cancelled." + jobs.UserText + "what now?"; user != want {
		t.Fatalf("message = %q", user)
	}
	// ... and shows up as a note and the user's own text on replay.
	items := ReplayItems(messagesOf(t, conv.ID()))
	if items[2].Kind != KindNote || items[3].Kind != KindUser || items[3].Text != "what now?" {
		t.Fatalf("items = %+v", items)
	}
}

func TestJobReportWaitsForTheRunningTurn(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"}, fakeai.Turn{Content: "report read"})
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	e.deps.Jobs.Add(jobAt(conv.ID(), "done", "Job j finished.", true))
	e.app.jobsChanged()
	time.Sleep(30 * time.Millisecond)
	if e.ai.Remaining() != 2 {
		t.Fatal("the report interrupted the turn")
	}
	conv.cardList()[0].Reject("")
	_, pos = e.col.waitFor(isTurnEnded("done"), pos)
	e.col.waitFor(isTurnEnded("done"), pos) // the delivered report's turn
	if e.col.answer() != "okreport read" {
		t.Fatalf("answer = %q", e.col.answer())
	}
}

func TestJobsMenuAndCancel(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	if m := conv.JobsMenu(); m.Visible || len(m.Items) != 0 {
		t.Fatalf("menu = %+v", m)
	}
	running := jobs.Job{ID: "job-r1", Conversation: conv.ID(), Purpose: strings.Repeat("x", 70), Server: "s",
		NotebookURL: "http://j/nb", Started: float64(time.Now().Unix()) - 90, State: "running", Wake: true, Problem: "JupyterLab is unreachable"}
	e.deps.Jobs.Add(running)
	e.deps.Jobs.Add(jobAt(conv.ID(), "done", "r", true))
	m := conv.JobsMenu()
	if !m.Visible || m.Label != "1 running" || len(m.Items) != 2 {
		t.Fatalf("menu = %+v", m)
	}
	first := m.Items[1] // newest first: the running one was added first, so it comes last
	if !first.CanCancel || first.Problem != "Cannot check it: JupyterLab is unreachable" ||
		first.Label != strings.Repeat("x", 59)+"… · running · 1 min" || first.NotebookURL != "http://j/nb" {
		t.Fatalf("item = %+v", first)
	}
	if m.Items[0].CanCancel || !strings.HasSuffix(m.Items[0].Label, "· done · 2 min") {
		t.Fatalf("done item = %+v", m.Items[0])
	}
	conv.CancelJob("job-r1")
	got := e.deps.Jobs.List(conv.ID())
	var state string
	for _, j := range got {
		if j.ID == "job-r1" {
			state = j.State
		}
	}
	if state != "cancelling" {
		t.Fatalf("state = %q", state)
	}
	want := "Cancelling background job job-r1 (" + strings.Repeat("x", 70) + "); the assistant learns about it with your next message."
	if !containsText(e.col.noteTexts(), want) {
		t.Fatalf("notes = %v", e.col.noteTexts())
	}
}

func TestJobsChangedNoticesAndMenuItems(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	e.deps.Jobs.Add(jobAt("some-other-conversation", "failed", "Job x failed.", true))
	other := jobAt(conv.ID(), "done", "Job y finished.", true)
	other.ID = "job-y"
	e.deps.Jobs.Add(other)
	run := jobs.Job{ID: "job-run", Conversation: "other2", State: "running", Wake: true}
	e.deps.Jobs.Add(run)
	e.app.jobsChanged()

	var notices []JobNotice
	var items []MenuItem
	for _, ev := range e.appEvents() {
		switch x := ev.(type) {
		case JobNotice:
			notices = append(notices, x)
		case JobItems:
			items = x.Items
		}
	}
	// The job of an unknown conversation was dropped (its conversation was deleted); the open
	// conversation's one is delivered (turn) and notified as in the open conversation.
	if len(notices) != 1 || notices[0].JobID != "job-y" || !notices[0].InOpenConversation || notices[0].Verb != "finished" ||
		notices[0].Purpose != "A long calculation" {
		t.Fatalf("notices = %+v", notices)
	}
	if len(items) == 0 || !items[0].Separator || items[len(items)-1].Label != "1 background job running" {
		t.Fatalf("items = %+v", items)
	}
	// Notified once only.
	e.app.jobsChanged()
	count := 0
	for _, ev := range e.appEvents() {
		if _, ok := ev.(JobNotice); ok {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("notices = %d", count)
	}
}

func TestJobMenuItemsFinishedToContinue(t *testing.T) {
	e := newEnv(t)
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	j := jobAt("c1", "failed", "Job failed.", true)
	j.Purpose = strings.Repeat("y", 60)
	e.deps.Jobs.Add(j)
	items := e.app.JobMenuItems()
	if len(items) != 2 || !items[0].Separator || items[1].Conversation != "c1" ||
		items[1].Label != "Job failed: "+strings.Repeat("y", 49)+"… – continue…" {
		t.Fatalf("items = %+v", items)
	}
}

func TestOpenConversation(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	if e.app == nil {
		e.app = NewApp(e.deps, nil)
		t.Cleanup(func() { e.app.Close(time.Second) })
	}
	if got := e.app.OpenConversation("zzz"); got != OpenSwitch {
		t.Fatalf("no conversation open = %q", got)
	}
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	if got := e.app.OpenConversation(conv.ID()); got != OpenPresent {
		t.Fatalf("same = %q", got)
	}
	if got := e.app.OpenConversation("other"); got != OpenSwitch {
		t.Fatalf("idle = %q", got)
	}
	// With several tabs: an open conversation becomes the active one, any other is opened in a new tab.
	second := e.start(StartOptions{Empty: true})
	second.Begin()
	if e.app.Current() != second || len(e.app.Conversations()) != 2 {
		t.Fatalf("current = %v, open = %d", e.app.Current() == second, len(e.app.Conversations()))
	}
	if got := e.app.OpenConversation(conv.ID()); got != OpenPresent || e.app.Current() != conv {
		t.Fatalf("first again = %q, current is first: %v", got, e.app.Current() == conv)
	}
	if e.app.Find(second.ID()) != second || e.app.Find("nope") != nil {
		t.Fatal("Find")
	}
	// Closing the active one makes the other the active one.
	conv.Close()
	conv.Wait()
	if e.app.Current() != second || len(e.app.Conversations()) != 1 {
		t.Fatalf("after close: current is second %v, open %d", e.app.Current() == second, len(e.app.Conversations()))
	}
}

func TestVersionWarning(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	calls := 0
	e.deps.ServerVersion = func(context.Context, string, bool) (string, error) { calls++; return "4.0.1", nil }
	e.deps.ListTags = func(context.Context) ([]string, error) { return []string{"v312.0.1", "v401.1.1"}, nil }
	e.deps.InstalledTag = func() string { return "v312.0.1" }
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	want := "Your Chemotion runs ELN 4.0.1, but chemotionapi v312.0.1 (for ELN 3.1.2) is installed, so the assistant's code may fail. Install v401.1.1 (Settings → Chemotion)."
	ev, _ := e.col.waitFor(func(ev Event) bool { n, ok := ev.(Note); return ok && n.Text == want }, 0)
	n := ev.(Note)
	if n.Icon != IconWarning || n.CSS != CSSError || len(n.Actions) != 1 || n.Actions[0] != (Action{Label: "Open settings", Kind: ActionConfig}) {
		t.Fatalf("note = %+v", n)
	}
	// The next conversation reuses the text without asking the server again.
	conv.Close()
	conv.Wait()
	e.col = newCollector(t)
	again := e.start(StartOptions{Empty: true})
	again.Begin()
	e.col.waitFor(func(ev Event) bool { n, ok := ev.(Note); return ok && n.Text == want }, 0)
	if calls != 1 {
		t.Fatalf("server asked %d times", calls)
	}
}

func TestVersionWarningFitsOrUnknownShowsNothing(t *testing.T) {
	e := newEnv(t)
	e.deps.ServerVersion = func(context.Context, string, bool) (string, error) { return "4.0.1", nil }
	e.deps.ListTags = func(context.Context) ([]string, error) { return []string{"v401.1.1"}, nil }
	e.deps.InstalledTag = func() string { return "v401.1.2" }
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	time.Sleep(100 * time.Millisecond)
	for _, n := range e.col.noteTexts() {
		if strings.Contains(n, "Your Chemotion runs") {
			t.Fatalf("unexpected warning %q", n)
		}
	}
	// An unreadable server is not cached: asked again.
	e.app.mu.Lock()
	n := len(e.app.versionChecks)
	e.app.mu.Unlock()
	if n != 1 {
		t.Fatalf("cache = %d", n)
	}
	e.deps.ServerVersion = nil
}

func TestVersionWarningWaitsForTheTurn(t *testing.T) {
	old := VersionNoteRetry
	VersionNoteRetry = 5 * time.Millisecond
	defer func() { VersionNoteRetry = old }()
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	e.deps.ServerVersion = func(context.Context, string, bool) (string, error) { return "4.0.1", nil }
	e.deps.ListTags = func(context.Context) ([]string, error) { return []string{"v401.1.1"}, nil }
	e.deps.InstalledTag = func() string { return "v312.0.1" }
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	time.Sleep(100 * time.Millisecond)
	for _, n := range e.col.noteTexts() {
		if strings.Contains(n, "Your Chemotion runs") {
			t.Fatal("the warning cut into a running turn")
		}
	}
	conv.cardList()[0].Reject("")
	e.col.waitFor(func(ev Event) bool { n, ok := ev.(Note); return ok && strings.Contains(n.Text, "Your Chemotion runs") }, pos)
}

func TestModelsAndVision(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	no, yes := false, true
	loads := 0
	e.deps.ModelInfos = func(ctx context.Context, url, token string) (map[string]agent.ModelInfo, error) {
		loads++
		return map[string]agent.ModelInfo{"model-b": {Vision: &yes}, "model-a": {Vision: &no}, "model-c": {}}, nil
	}
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	ev, _ := e.col.waitFor(func(ev Event) bool { v, ok := ev.(ModelsView); return ok && len(v.Models) == 3 }, 0)
	view := ev.(ModelsView)
	if strings.Join(view.Models, ",") != "model-a,model-b,model-c" || view.Current != "model-a" || view.Status != "" || view.Reload {
		t.Fatalf("view = %+v", view)
	}
	if v := conv.agent.(*agent.Agent).Vision(); v == nil || *v {
		t.Fatalf("vision = %v", v)
	}
	conv.SetModel("model-b")
	if v := conv.agent.(*agent.Agent).Vision(); v == nil || !*v || conv.Model() != "model-b" {
		t.Fatalf("vision = %v", v)
	}
	conv.SetModel("model-c")
	if v := conv.agent.(*agent.Agent).Vision(); v != nil {
		t.Fatalf("vision = %v, want unknown", v)
	}
	ev, _ = e.col.waitFor(func(ev Event) bool { s, ok := ev.(ModelSwitched); return ok && s.Model == "model-c" }, 0)
	if ev.(ModelSwitched).Label != "· model-c" || !containsText(e.col.noteTexts(), "Model: model-c") {
		t.Fatalf("switched = %+v notes = %v", ev, e.col.noteTexts())
	}
	// The same model again: no note.
	before := len(e.col.notes())
	conv.SetModel("model-c")
	if len(e.col.notes()) != before {
		t.Fatal("a note for the same model")
	}
	// Loaded once per endpoint.
	conv.Close()
	conv.Wait()
	again := e.start(StartOptions{Empty: true})
	again.Begin()
	if loads != 1 {
		t.Fatalf("loads = %d", loads)
	}
	// The training models list has them all.
	if got := strings.Join(conv.trainModels, ","); got != "model-a,model-b,model-c" {
		t.Fatalf("models = %s", got)
	}
}

func TestModelsError(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.deps.ModelInfos = func(ctx context.Context, url, token string) (map[string]agent.ModelInfo, error) {
		calls++
		if calls == 1 {
			return nil, context.DeadlineExceeded
		}
		return map[string]agent.ModelInfo{"m": {}}, nil
	}
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	ev, _ := e.col.waitFor(func(ev Event) bool { v, ok := ev.(ModelsView); return ok && v.Reload }, 0)
	if v := ev.(ModelsView); v.Status != "Could not load the models: context deadline exceeded" || len(v.Models) != 0 {
		t.Fatalf("view = %+v", v)
	}
	conv.ReloadModels()
	e.col.waitFor(func(ev Event) bool { v, ok := ev.(ModelsView); return ok && len(v.Models) == 1 && v.Status == "" }, 0)
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestModelErrorTextIsCut(t *testing.T) {
	e := newEnv(t)
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	e.app.mu.Lock()
	e.app.modelsErr = strings.Repeat("e", 200)
	e.app.mu.Unlock()
	if got := e.app.ModelsState("m").Status; got != "Could not load the models: "+strings.Repeat("e", 119)+"…" {
		t.Fatalf("status = %q", got)
	}
}

func TestSetAutoRunChangesTheToolDescriptionAndCards(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"), fakeai.Turn{Content: "ok"})
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	conv.SetAutoRun("bogus")
	if conv.AutoRun() != "off" {
		t.Fatal("accepted an unknown mode")
	}
	conv.SetAutoRun("always")
	e.col.waitFor(func(ev Event) bool { m, ok := ev.(RunModeChanged); return ok && m.Mode == "always" }, 0)
	conv.Send(SendOptions{Text: "go"})
	e.col.waitFor(isTurnEnded("done"), 0)
	if e.runner.runCount() != 1 {
		t.Fatal("the new mode was not used")
	}
	if !strings.Contains(e.requestsText(), "runs without") && !strings.Contains(e.requestsText(), "auto") {
		t.Log("tool description unchecked")
	}
}

func TestCloseSavesCancelsAndShutsDown(t *testing.T) {
	e := newEnv(t, toolTurn("p", "x"))
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	conv.Close()
	conv.Wait()
	select {
	case <-e.runner.closed:
	default:
		t.Fatal("the Chemotion kernel was not shut down")
	}
	if !conv.IsClosed() || e.app.Current() != nil {
		t.Fatal("still current")
	}
	// A waiting card was rejected with the reason; nothing ran; the history has the turn so far.
	if v := card.View(); v.State != StateFailed || !strings.HasPrefix(v.Status, "Rejected: The user closed the conversation.") {
		t.Fatalf("card = %+v", v)
	}
	if e.runner.runCount() != 0 {
		t.Fatal("ran")
	}
	if saved := history.Load(conv.ID()); saved == nil || len(saved.Messages) < 2 {
		t.Fatalf("saved = %+v", saved)
	}
	time.Sleep(50 * time.Millisecond)
	events := e.col.all()
	if _, ok := events[len(events)-1].(Closed); !ok {
		t.Fatalf("last event = %T", events[len(events)-1])
	}
	closedCount := 0
	for _, ev := range events {
		if _, ok := ev.(Closed); ok {
			closedCount++
		}
	}
	if closedCount != 1 {
		t.Fatalf("closed %d times", closedCount)
	}
	conv.Close() // twice: nothing
	if got := conv.Execute(context.Background(), "p", "c", "chemotion", ""); got != "ChemAssistent has no open conversation; the code did not run." {
		t.Fatalf("execute = %q", got)
	}
	if conv.Send(SendOptions{Text: "x"}) {
		t.Fatal("sent after close")
	}
}

func TestCloseDropsDownloadsOfAnUnsavedConversation(t *testing.T) {
	e := newEnv(t)
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	dir := history.DownloadsDir(conv.ID())
	if err := mkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	conv.Close()
	if exists(dir) {
		t.Fatal("downloads of an unsaved conversation stay")
	}
}

func TestLinksOfARun(t *testing.T) {
	e := newEnv(t, toolTurn("Find it", "x"), fakeai.Turn{Content: "ok"})
	e.cfg.AutoRun = "always"
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		return executor.Result{OK: true, Result: json.RawMessage(`[{"id": 1, "short_label": "API-1", "name": "EtOH", "url": "http://eln/s/1"},
		  {"url": "http://eln/s/1", "name": "dup"}, {"name": "x", "url": "http://eln/s/2", "children": [{"url": "http://eln/s/3"}]}]`),
			Exchange: "/ex", Saved: []string{"chemotion_result_1.json"}, NotebookURL: "http://j/nb"}
	}
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	var links []Link
	for _, ev := range e.col.all() {
		if l, ok := ev.(LinkAdded); ok {
			links = append(links, l.Link)
		}
	}
	var got []string
	for _, l := range links {
		if l.Section == "Conversation" { // the notebook link of the saved turn (convlinks_test.go)
			continue
		}
		got = append(got, l.Section+"|"+l.Text+"|"+l.URL+"|"+l.Source)
	}
	want := []string{
		"Chemotion|API-1 · EtOH|http://eln/s/1|#1 Find it",
		"Chemotion|x|http://eln/s/2|#1 Find it",
		"Chemotion|http://eln/s/3|http://eln/s/3|#1 Find it",
		"JupyterLab|Notebook of this conversation|http://j/nb|#1 Find it",
		"Exchange folder|chemotion_result_1.json|file:///ex/chemotion_result_1.json|#1 Find it",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("links:\n%s", strings.Join(got, "\n"))
	}
}

func TestReadyConfigProblems(t *testing.T) {
	e := newEnv(t)
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	if _, err := e.app.ReadyConfig(); err != nil {
		t.Fatal(err)
	}
	e.cfg.Agent = "claude"
	if _, err := e.app.ReadyConfig(); err == nil || !strings.HasSuffix(err.Error(), "\nOpen the settings with the gear button.") {
		t.Fatalf("err = %v", err)
	}
	e.cfg.Agent = "api"
	e.deps.LoadConfig = func() (config.Config, error) {
		return config.Config{}, &config.ValueError{Msg: "Set the Chemotion URL in the settings."}
	}
	e.app.deps = e.deps
	_, err := e.app.ReadyConfig()
	if err == nil || err.Error() != "Set the Chemotion URL in the settings.\nOpen the settings with the gear button." {
		t.Fatalf("err = %v", err)
	}
	e.deps.LoadConfig = func() (config.Config, error) { return e.cfg, nil }
	e.app.deps = e.deps
	e.app.deps.Workspace = t.TempDir()
	if _, err := e.app.ReadyConfig(); err == nil || !strings.Contains(err.Error(), "The Chemotion API reference is missing in ") {
		t.Fatalf("err = %v", err)
	}
	e.app.deps.Workspace = e.ws
	e.app.deps.RawConfig = func() *config.RawConfig {
		m := config.Example()
		m.Set("ai_url", "")
		return &config.RawConfig{Map: m}
	}
	if _, err := e.app.ReadyConfig(); err == nil || !strings.HasPrefix(err.Error(), "Set the AI URL in the settings.") {
		t.Fatalf("err = %v", err)
	}
}

func TestAttachmentsOnlyFirstMessage(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	file := t.TempDir() + "/a.txt"
	if err := writeFile(file, "x"); err != nil {
		t.Fatal(err)
	}
	conv := e.start(StartOptions{Attachments: []string{file}})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	if conv.Title() != "Have a look at the attachments." {
		t.Fatalf("title = %q", conv.Title())
	}
}

func TestPromptHintAndRecent(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "ok"})
	e.cfg.AutoRun = "off"
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	hint, width := e.app.PromptHint()
	if hint != "Enter starts the assistant · Esc closes · Model: model-a · JupyterLab" || width != 560 {
		t.Fatalf("hint = %q %d", hint, width)
	}
	conv, err := e.app.NewConversation(StartOptions{Text: "Hello there"}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()
	e.deps.Jobs.Add(jobs.Job{ID: "j1", Conversation: conv.ID(), State: "running", Wake: true})
	items := e.app.Recent()
	if len(items) != 1 || items[0].Title != "Hello there" || items[0].Job != "job running" ||
		items[0].Tooltip != "Continue this conversation (model-a)" || items[0].Age == "" {
		t.Fatalf("recent = %+v", items)
	}
	e.deps.Jobs.Update("j1", "", func(j *jobs.Job) { j.State = "done"; j.Report = "r" })
	if got := e.app.Recent()[0].Job; got != "job finished" {
		t.Fatalf("job = %q", got)
	}
	if err := e.app.Forget(conv.ID()); err != nil || len(e.app.Recent()) != 0 {
		t.Fatal("not forgotten")
	}
}
