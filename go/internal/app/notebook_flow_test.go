package app

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// uploadRunner is a fakeRunner that takes the copy of the notebook (what jupyter.Bridge does).
type uploadRunner struct {
	*fakeRunner
	mu      sync.Mutex
	uploads [][]byte
	fail    bool
}

func (u *uploadRunner) PutConversation(ctx context.Context, data []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail {
		return os.ErrPermission
	}
	u.uploads = append(u.uploads, append([]byte(nil), data...))
	return nil
}

func (u *uploadRunner) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.uploads)
}

func withUploads(e *env) *uploadRunner {
	u := &uploadRunner{fakeRunner: e.runner}
	e.deps.NewRunner = func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error) {
		return u, nil
	}
	return u
}

func TestCardsAreSavedInTheNotebookAndReplayedFromIt(t *testing.T) {
	e := newEnv(t, toolTurn("Make it", "result = 1"), fakeai.Turn{Content: "All done."})
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		return executor.Result{OK: true, Stdout: "printed\n", Result: []byte(`{"id": 7, "url": "http://eln/7"}`)}
	}
	conv := e.start(StartOptions{Text: "Please"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("result = 2") // edited
	e.col.waitFor(isTurnEnded("done"), pos)

	saved := history.Load(conv.ID())
	if saved == nil || len(saved.Cards) != 1 {
		t.Fatalf("saved = %+v", saved)
	}
	c := saved.Cards[0]
	if c.CallID == "" || c.Code != "result = 2" || c.OriginalCode != "result = 1" || c.Decision != "edited" || c.State != notebook.StateDone ||
		c.Stdout != "printed\n" || string(c.Result) != `{"id":7,"url":"http://eln/7"}` || c.OK == nil || !*c.OK || c.DurationS == nil || c.Turn != 1 ||
		c.Number != 1 || c.Purpose != "Make it" {
		t.Errorf("card = %+v", c)
	}
	conv.Close()
	conv.Wait()

	// Continued: the card comes back as a read-only replay item, later cards are numbered on.
	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	again.Begin()
	again.ShowSaved()
	ev, _ := e.col.waitFor(func(ev Event) bool { _, ok := ev.(Replay); return ok }, 0)
	items := ev.(Replay).Replayer.Next()
	var cards []*CardView
	for _, it := range items {
		if it.Kind == KindCard {
			cards = append(cards, it.Card)
		}
	}
	if len(cards) != 1 || cards[0].Code != "result = 2" || cards[0].Result == nil || !strings.Contains(string(cards[0].Result.Result), `"id":7`) {
		t.Fatalf("cards = %+v", cards)
	}
	if again.cardCount != 1 {
		t.Errorf("cardCount = %d", again.cardCount)
	}
}

func TestRejectedAndWaitingCardsAreRecorded(t *testing.T) {
	e := newEnv(t, toolTurn("Delete", "x.delete()"), fakeai.Turn{Content: "Ok."}, toolTurn("Wait", "y = 1"))
	conv := e.start(StartOptions{Text: "go"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Reject("no")
	e.col.waitFor(isTurnEnded("done"), pos)
	saved := history.Load(conv.ID())
	if len(saved.Cards) != 1 || saved.Cards[0].State != notebook.StateRejected || saved.Cards[0].Decision != "rejected" ||
		!strings.Contains(saved.Cards[0].Status, "Rejected: no") {
		t.Fatalf("%+v", saved.Cards)
	}
	// A second message: its card waits when the window closes.
	conv.Send(SendOptions{Text: "again"})
	e.col.waitFor(func(ev Event) bool { a, ok := ev.(CardAdded); return ok && a.Card.Number == 2 }, 0)
	conv.Close()
	conv.Wait()
	saved = history.Load(conv.ID())
	if len(saved.Cards) != 2 || saved.Cards[1].State != notebook.StateAbandoned || saved.Cards[1].Code != "y = 1" {
		t.Fatalf("%+v", saved.Cards)
	}
}

func TestNoCredentialsInTheNotebook(t *testing.T) {
	e := newEnv(t, toolTurn("Use it", `print("hello")`), fakeai.Turn{Content: "Done."})
	secrets := []string{"S3cretPassw0rd-eln", "tok-SECRET-ai", "chemtoken_SECRET-eln", "jupyter-SECRET-token"}
	e.cfg.Password, e.cfg.AIToken, e.cfg.ChemotionToken, e.cfg.JupyterToken = secrets[0], secrets[1], secrets[2], secrets[3]
	up := withUploads(e)
	conv := e.start(StartOptions{Text: "Please"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run(`print("hello")`)
	e.col.waitFor(isTurnEnded("done"), pos)
	conv.Close()
	conv.Wait()

	raw, err := os.ReadFile(history.Path(conv.ID()))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range secrets {
		if bytes.Contains(raw, []byte(s)) {
			t.Errorf("the notebook contains %q", s)
		}
		for _, data := range up.uploads {
			if bytes.Contains(data, []byte(s)) {
				t.Errorf("the copy contains %q", s)
			}
		}
	}
	if len(up.uploads) == 0 {
		t.Error("nothing uploaded")
	}
}

func TestTheNotebookIsCopiedToJupyterAfterEverySave(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "one"}, fakeai.Turn{Content: "two"})
	up := withUploads(e)
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	waitUntil(t, func() bool { return up.count() >= 1 })
	conv.Send(SendOptions{Text: "second"})
	e.col.waitFor(isTurnEnded("done"), pos)
	waitUntil(t, func() bool { return up.count() >= 2 })
	conv.Close()
	conv.Wait()
	up.mu.Lock()
	defer up.mu.Unlock()
	last, err := notebook.Parse(up.uploads[len(up.uploads)-1])
	if err != nil || len(last.Messages) != 4 || last.Title != "first" {
		t.Fatalf("%v %+v", err, last)
	}
	disk, _ := os.ReadFile(history.Path(conv.ID()))
	if !bytes.Equal(disk, up.uploads[len(up.uploads)-1]) {
		t.Error("the copy is not the local file")
	}
}

func TestAFailedCopyIsOnlyLogged(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "one"})
	up := withUploads(e)
	up.fail = true
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()
	if history.Load(conv.ID()) == nil {
		t.Fatal("the local notebook is gone")
	}
}

func TestNoCopyWithoutJupyterLab(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "one"})
	e.cfg.JupyterURL = ""
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()
	if history.Load(conv.ID()) == nil {
		t.Fatal("not saved")
	}
}

func TestModelNoteSurvivesTheHistory(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "one"}, fakeai.Turn{Content: "two"})
	conv := e.start(StartOptions{Text: "first"})
	conv.Begin()
	_, pos := e.col.waitFor(isTurnEnded("done"), 0)
	conv.SetModel("model-b")
	conv.Send(SendOptions{Text: "second"})
	e.col.waitFor(isTurnEnded("done"), pos)
	conv.Close()
	conv.Wait()
	saved := history.Load(conv.ID())
	if len(saved.Notes) != 1 || saved.Notes[0].Text != "Model: model-b" || saved.Notes[0].After != 2 {
		t.Fatalf("%+v", saved.Notes)
	}
	items := ReplayItemsWith(messagesOf(t, conv.ID()), saved.Cards, saved.Notes, "")
	var texts []string
	for _, it := range items {
		texts = append(texts, it.Kind+":"+it.Text)
	}
	if got := strings.Join(texts, "|"); got != "user:first|assistant:one|note:Model: model-b|user:second|assistant:two" {
		t.Errorf("replay = %s", got)
	}
}

// What history_access hands the agent: the notebooks, readable and searchable with the file tools.
func TestHistoryAccessReadsNotebooks(t *testing.T) {
	e := newEnv(t, toolTurn("Find", "print('needle-in-code')"), fakeai.Turn{Content: "haystack answer"})
	conv := e.start(StartOptions{Text: "Please look"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("print('needle-in-code')")
	e.col.waitFor(isTurnEnded("done"), pos)
	conv.Close()
	conv.Wait()

	sb := tools.NewSandbox(e.ws, "", true, paths.HistoryDir())
	list := sb.Call("list_files", map[string]any{"path": paths.HistoryDir()})
	if !strings.Contains(list.Text, conv.ID()+".ipynb") {
		t.Fatalf("list = %s", list.Text)
	}
	title := sb.Call("grep", map[string]any{"pattern": `^   "title":`, "path": paths.HistoryDir()})
	if !strings.Contains(title.Text, "Please look") {
		t.Errorf("grep title = %s", title.Text)
	}
	hit := sb.Call("grep", map[string]any{"pattern": "needle-in-code", "path": paths.HistoryDir()})
	if !strings.Contains(hit.Text, conv.ID()+".ipynb") {
		t.Errorf("grep code = %s", hit.Text)
	}
	read := sb.Call("read_file", map[string]any{"path": history.Path(conv.ID())})
	if !strings.Contains(read.Text, `"cell_type": "code"`) || read.Failed {
		t.Errorf("read = %.200s", read.Text)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// Exchanged files go into the notebook (and so into its JupyterLab copy) relative to the exchange
// folder; a replay makes them absolute again.
func TestNotebookKeepsNoAbsolutePaths(t *testing.T) {
	e := newEnv(t, toolTurn("Plot", "x = 1"), fakeai.Turn{Content: "ok"})
	up := withUploads(e)
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		return executor.Result{OK: true, Exchange: history.ExchangeDir("placeholder"), Saved: []string{"out.csv"}}
	}
	conv := e.start(StartOptions{Text: "go"})
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		return executor.Result{OK: true, Exchange: conv.ExchangeDir(), Saved: []string{"sub/out.csv"}, Figures: []string{"fig_1.png"}}
	}
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("x = 1")
	e.col.waitFor(isTurnEnded("done"), pos)
	waitUntil(t, func() bool { return up.count() >= 1 })
	conv.Close()
	conv.Wait()

	saved := history.Load(conv.ID())
	if len(saved.Cards) != 1 || len(saved.Cards[0].Files) != 2 {
		t.Fatalf("%+v", saved.Cards)
	}
	for _, f := range saved.Cards[0].Files {
		if strings.HasPrefix(f, "/") || strings.Contains(f, conv.ExchangeDir()) {
			t.Errorf("absolute path %q", f)
		}
	}
	raw, _ := os.ReadFile(history.Path(conv.ID()))
	home := os.Getenv("XDG_STATE_HOME")
	for _, data := range append([][]byte{raw}, up.uploads...) {
		if bytes.Contains(data, []byte(home)) {
			t.Error("the state directory is in the notebook or its copy")
		}
	}
	view := ViewOf(saved.Cards[0], conv.ExchangeDir())
	if got := view.Result.ExchangedFiles; len(got) != 2 || !strings.HasPrefix(got[0], conv.ExchangeDir()) {
		t.Errorf("replayed files %v", got)
	}
	if got := relativeFiles("/ex/dir", []string{"/ex/dir/a/b.png", "/other/c.png", "d.csv"}); strings.Join(got, ",") != "a/b.png,c.png,d.csv" {
		t.Errorf("relativeFiles = %v", got)
	}
}

// A rejected card converted from an old conversation shows the reason like a live card, also when it
// was converted before the status carried it (the answer is in its Notes).
func TestReplayedRejectedCardShowsTheReason(t *testing.T) {
	rec := notebook.Card{Number: 1, Target: "chemotion", State: notebook.StateRejected, Synthesized: true,
		Status: "Rejected. The code did not run.", Notes: []string{"The user rejected the code; it did not run. Reason: wrong sample"}}
	if got := ViewOf(rec, "").Status; got != "Rejected: wrong sample. The code did not run." {
		t.Errorf("status %q", got)
	}
	rec.Notes = []string{"The user rejected the code; it did not run. No reason was given; ask the user what to do instead."}
	if got := ViewOf(rec, "").Status; got != "Rejected. The code did not run." {
		t.Errorf("status %q", got)
	}
}
