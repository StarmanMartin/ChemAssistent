package app

// G14 tests: subagents in a conversation. Parent and children talk to one endpoint at once, so fakeai's
// scripted queue (answers in arrival order) would be a race: routedAI picks every answer from the request.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

func newRoutedAI(t *testing.T, pick func(body map[string]any) fakeai.Turn) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"model-a"}]}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		turn := pick(body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range fakeai.TurnChunks(turn) {
			raw, _ := json.Marshal(c)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if options, _ := body["stream_options"].(map[string]any); options["include_usage"] == true {
			raw, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sentMsgs(body map[string]any) []map[string]any {
	var out []map[string]any
	list, _ := body["messages"].([]any)
	for _, m := range list {
		if mm, ok := m.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func msgText(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}

// delegatePick: the main agent delegates the tasks and then answers "merged"; a child runs execute_python
// once (purpose "do <task>") and answers "answer <task>". The tasks must not contain whitespace.
func delegatePick(tasks ...string) func(map[string]any) fakeai.Turn {
	return func(body map[string]any) fakeai.Turn {
		msgs := sentMsgs(body)
		if strings.Contains(msgText(msgs[0]), "You are subagent") {
			task := ""
			for _, m := range msgs {
				if m["role"] == "user" {
					task = strings.SplitN(msgText(m), "\n\nContext:", 2)[0]
					break
				}
			}
			if msgs[len(msgs)-1]["role"] == "tool" {
				return fakeai.Turn{Content: "answer " + task}
			}
			return fakeai.Turn{Content: "working on " + task, ToolCalls: []fakeai.Call{{ID: "c-" + task, Name: "execute_python",
				Arguments: map[string]any{"purpose": "do " + task, "code": "result = '" + task + "'"}}}}
		}
		if msgs[len(msgs)-1]["role"] == "tool" {
			return fakeai.Turn{Content: "merged"}
		}
		if msgText(msgs[len(msgs)-1]) == "more" {
			return fakeai.Turn{Content: "fine"}
		}
		var calls []fakeai.Call
		for i, task := range tasks {
			calls = append(calls, fakeai.Call{ID: fmt.Sprintf("d%d", i+1), Name: "delegate_task", Arguments: map[string]any{"task": task}})
		}
		return fakeai.Turn{ToolCalls: calls}
	}
}

func subEnv(t *testing.T, tasks ...string) (*env, *Conversation) {
	t.Helper()
	e := newEnv(t)
	e.cfg.AIURL = newRoutedAI(t, delegatePick(tasks...)).URL + "/v1"
	conv := e.start(StartOptions{Text: "split it"})
	conv.Begin()
	return e, conv
}

// waitCards waits until n cards were added; returns their views by subagent ID.
func waitCards(e *env, n int) map[string]CardView {
	e.t.Helper()
	got := map[string]CardView{}
	pos := 0
	for len(got) < n {
		var ev Event
		ev, pos = e.col.waitFor(isCardAdded, pos)
		v := ev.(CardAdded).Card
		got[v.Subagent] = v
	}
	return got
}

func subEvents(c *collector) (started, changed []SubagentView, order []string) {
	for _, ev := range c.all() {
		switch e := ev.(type) {
		case SubagentStarted:
			started = append(started, e.Sub)
			order = append(order, "start:"+e.Sub.ID)
		case SubagentChanged:
			changed = append(changed, e.Sub)
			order = append(order, "change:"+e.Sub.ID)
		case CardAdded:
			order = append(order, "card:"+e.Card.Subagent)
		}
	}
	return
}

func TestTwoSubagentsWithWaitingCards(t *testing.T) {
	e, conv := subEnv(t, "alpha", "beta")
	cards := waitCards(e, 2)
	for _, id := range []string{"d1", "d2"} {
		v, ok := cards[id]
		if !ok || !v.Actions || v.State != StateWaiting {
			t.Fatalf("card of %s = %+v (cards %v)", id, v, cards)
		}
	}
	if cards["d1"].Purpose != "do alpha" || cards["d2"].Purpose != "do beta" || cards["d1"].Number == cards["d2"].Number {
		t.Fatalf("cards = %+v", cards)
	}
	// Both children still run while both cards wait.
	if s, _, _ := subEvents(e.col); len(s) != 2 {
		t.Fatalf("started = %v", s)
	}
	if conv.WaitingCards() != 2 {
		t.Fatalf("waiting = %d", conv.WaitingCards())
	}
	for _, card := range conv.cardList() {
		card.Run(card.req.Code)
	}
	e.col.waitFor(isTurnEnded("done"), 0)

	started, changed, order := subEvents(e.col)
	pos := map[string]int{}
	for i, o := range order {
		if _, ok := pos[o]; !ok {
			pos[o] = i
		}
	}
	for _, id := range []string{"d1", "d2"} {
		if pos["start:"+id] > pos["card:"+id] {
			t.Fatalf("card before its start: %v", order)
		}
	}
	if started[0].State != SubagentRunning || started[0].Status != "Working…" {
		t.Fatalf("started = %+v", started)
	}
	final := map[string]SubagentView{}
	for _, v := range changed {
		final[v.ID] = v
	}
	for id, task := range map[string]string{"d1": "alpha", "d2": "beta"} {
		v := final[id]
		if v.State != SubagentDone || v.Answer != "answer "+task || v.Text != "" || v.Status != "Done." || v.Task != task {
			t.Fatalf("final %s = %+v", id, v)
		}
	}
	// Texts of the children reached their blocks, not the chat.
	sawText := false
	for _, v := range changed {
		sawText = sawText || strings.HasPrefix(v.Text, "working on")
	}
	if !sawText {
		t.Fatalf("no child text in the blocks: %+v", changed)
	}
	if e.col.answer() != "merged" {
		t.Fatalf("main chat text = %q", e.col.answer())
	}
	for _, n := range e.col.noteTexts() {
		if strings.Contains(n, "do alpha") || strings.Contains(n, "do beta") {
			t.Fatalf("a subagent card has a line in the main chat: %q", n)
		}
	}
	// Busy: "Subagents working…" while they run.
	if !hasBusy(e.col, SubagentsWorking) {
		t.Fatal("no Subagents working… status")
	}

	// Saved: both records with their messages and usage, the cards with their subagent.
	saved := history.Load(conv.ID())
	if len(saved.Subagents) != 2 {
		t.Fatalf("subagents = %+v", saved.Subagents)
	}
	for i, rec := range saved.Subagents {
		task := []string{"alpha", "beta"}[i]
		if rec.State != notebook.SubagentDone || rec.Answer != "answer "+task || len(rec.Messages) == 0 || len(rec.Usage) != 2 || rec.Index != i+1 {
			t.Fatalf("record %d = %+v", i, rec)
		}
	}
	bySub := map[string]int{}
	for _, c := range saved.Cards {
		bySub[c.Subagent]++
	}
	if bySub["d1"] != 1 || bySub["d2"] != 1 || len(saved.Cards) != 2 {
		t.Fatalf("saved cards = %+v", saved.Cards)
	}
	// Usage: parent 2 requests + 2 per child = 6 x (10 in, 5 out), saved and shown.
	if got := saved.Usage["input_tokens"]; fmt.Sprint(got) != "60" || fmt.Sprint(saved.Usage["requests"]) != "6" {
		t.Fatalf("saved usage = %v", saved.Usage)
	}
	var last UsageChanged
	for _, ev := range e.col.all() {
		if u, ok := ev.(UsageChanged); ok {
			last = u
		}
	}
	if last.Total.Input != 60 || last.Total.Output != 30 {
		t.Fatalf("usage line = %+v", last)
	}
}

func TestSubagentsReplayWhenContinued(t *testing.T) {
	e, conv := subEnv(t, "alpha", "beta")
	waitCards(e, 2)
	for _, card := range conv.cardList() {
		card.Run(card.req.Code)
	}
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
	ev, _ := e.col.waitFor(func(ev Event) bool { _, ok := ev.(Replay); return ok }, 0)
	var kinds []string
	var subs []ReplayItem
	for _, it := range ev.(Replay).Replayer.Next() {
		kinds = append(kinds, it.Kind)
		if it.Kind == KindSubagent {
			subs = append(subs, it)
		}
	}
	if got := strings.Join(kinds, "|"); got != "user|subagent|subagent|assistant" {
		t.Fatalf("replay = %s", got)
	}
	for i, it := range subs {
		task := []string{"alpha", "beta"}[i]
		if it.Sub.State != SubagentDone || it.Sub.Answer != "answer "+task || len(it.SubCards) != 1 ||
			it.SubCards[0].Subagent != it.Sub.ID || it.SubCards[0].Actions || it.SubCards[0].State != StateDone {
			t.Fatalf("sub %d = %+v cards %+v", i, it.Sub, it.SubCards)
		}
	}
	// The notebook keeps them through another save; the agent continues its numbering.
	if len(again.subagentRecords()) != 2 {
		t.Fatal("records lost")
	}
	if !again.Send(SendOptions{Text: "more"}) {
		t.Fatal("cannot continue")
	}
	e.col.waitFor(isTurnEnded("done"), 0)
	if got := len(history.Load(conv.ID()).Subagents); got != 2 {
		t.Fatalf("subagents after continuing = %d", got)
	}
}

func TestCancelWhileSubagentCardsWait(t *testing.T) {
	e, conv := subEnv(t, "alpha", "beta")
	waitCards(e, 2)
	conv.Cancel()
	e.col.waitFor(isTurnEnded("stopped"), 0)
	_, changed, _ := subEvents(e.col)
	final := map[string]SubagentView{}
	for _, v := range changed {
		final[v.ID] = v
	}
	for _, id := range []string{"d1", "d2"} {
		if final[id].State != SubagentStopped || final[id].Status != "Stopped." {
			t.Fatalf("final %s = %+v", id, final[id])
		}
	}
	saved := history.Load(conv.ID())
	if len(saved.Subagents) != 2 || saved.Subagents[0].State != notebook.SubagentStopped {
		t.Fatalf("saved = %+v", saved.Subagents)
	}
	for _, c := range saved.Cards {
		if c.State != notebook.StateAbandoned {
			t.Fatalf("card %d = %s", c.Number, c.State)
		}
	}
	conv.Close()
	conv.Wait()
}

func TestSubagentSystemPrompts(t *testing.T) {
	var systems []string
	e := newEnv(t)
	inner := delegatePick("alpha")
	e.cfg.AIURL = newRoutedAI(t, func(body map[string]any) fakeai.Turn {
		systems = append(systems, msgText(sentMsgs(body)[0]))
		return inner(body)
	}).URL + "/v1"
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	waitCards(e, 1)
	conv.cardList()[0].Run("result = 1")
	e.col.waitFor(isTurnEnded("done"), 0)
	main, child := systems[0], ""
	for _, s := range systems {
		if strings.Contains(s, "You are subagent 1") {
			child = s
		}
	}
	if !strings.Contains(main, "## Subagents") || child == "" || strings.Contains(child, "## Subagents") {
		t.Fatalf("main has paragraph: %v, child: %q", strings.Contains(main, "## Subagents"), child)
	}
}
