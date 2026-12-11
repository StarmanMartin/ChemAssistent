package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// fakeCatalog is the App's catalog kernel: a fixed list, renders to a comment line + code.
type fakeCatalog struct {
	gate    chan struct{} // when set, ListTools waits for it (a slow catalog kernel)
	mu      sync.Mutex
	listed  int
	closed  int
	renders []string
	tools   []chemmcp.Tool
	listErr error
}

func (f *fakeCatalog) Source() chemmcp.Source { return f }
func (f *fakeCatalog) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}
func (f *fakeCatalog) ListTools(context.Context) ([]chemmcp.Tool, error) {
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return f.tools, f.listErr
}
func (f *fakeCatalog) RenderTool(_ context.Context, name string, args map[string]any, _ bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renders = append(f.renders, name)
	if name == "create_collection" {
		if _, ok := args["name"]; !ok {
			return "", &kernel.ToolError{Msg: "name is required"}
		}
	}
	return "result = instance.tool(" + name + ")\n", nil
}

func chemTools() []chemmcp.Tool {
	obj := map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}
	return []chemmcp.Tool{
		{Name: "list_collections", Description: "Lists.", InputSchema: obj, Effect: "read"},
		{Name: "create_collection", Description: "Creates.", InputSchema: obj, Effect: "write"},
		{Name: "delete_collection", Description: "Deletes.", InputSchema: obj, Effect: "destructive"},
		{Name: "list_admin", Description: "Admin.", InputSchema: obj, Effect: "read", Extended: true},
	}
}

// chemEnv is an env whose workspace has the catalog marker and whose App has a fakeCatalog.
func chemEnv(t *testing.T, script ...fakeai.Turn) (*env, *fakeCatalog) {
	t.Helper()
	e := newEnv(t, script...)
	marker := filepath.Join(e.ws, chemmcp.Marker)
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	cat := &fakeCatalog{tools: chemTools()}
	e.deps.NewCatalog = func(config.Config, string) CatalogHandle { return cat }
	return e, cat
}

func chemCall(name string, args map[string]any) fakeai.Turn {
	return fakeai.Turn{ToolCalls: []fakeai.Call{{Name: name, Arguments: args}}}
}

func toolNames(req map[string]any) []string {
	var out []string
	list, _ := req["tools"].([]any)
	for _, t := range list {
		fn, _ := t.(map[string]any)["function"].(map[string]any)
		out = append(out, fn["name"].(string))
	}
	return out
}

func TestChemotionToolCardAndRun(t *testing.T) {
	e, cat := chemEnv(t, chemCall("chemotion_create_collection", map[string]any{"name": "X"}), fakeai.Turn{Content: "Done."})
	conv := e.start(StartOptions{Text: "Make X"})
	if conv.Chemotion() == nil || len(conv.Chemotion().Tools()) != 3 {
		t.Fatalf("tools = %+v", conv.Chemotion())
	}
	conv.Begin()
	ev, pos := e.col.waitFor(isCardAdded, 0)
	view := ev.(CardAdded).Card
	if view.Target != "chemotion" || view.ChemotionTool != "create_collection" || view.Effect != "write" ||
		view.Tool != "chemotion_create_collection" || view.Code != "result = instance.tool(create_collection)\n" ||
		view.Tag != "chemotion · create_collection" || !strings.Contains(view.Arguments, `"name"`) || !view.Actions {
		t.Fatalf("view = %+v", view)
	}
	// The card's note follows CardAdded: wait for it (reading the notes right away raced).
	e.col.waitFor(func(ev Event) bool {
		n, ok := ev.(Note)
		return ok && strings.HasSuffix(n.Text, "· chemotion · create_collection")
	}, pos)
	conv.cardList()[0].Run(view.Code)
	e.col.waitFor(isTurnEnded("done"), pos)
	if e.runner.runCount() != 1 || e.runner.runs[0].Target != "chemotion" || e.runner.runs[0].Code != view.Code {
		t.Fatalf("runs = %+v", e.runner.runs)
	}
	if got := toolNames(e.ai.Requests()[0]); !contains(got, "chemotion_create_collection") || contains(got, "chemotion_list_admin") ||
		!contains(got, "execute_python") {
		t.Fatalf("tools offered = %v", got)
	}
	if cat.listed != 1 {
		t.Fatalf("listed %d times", cat.listed)
	}
	if !strings.Contains(e.requestsText(), "chemotion_") {
		t.Fatal("system prompt lacks the chemotion_ bullets")
	}
}

func TestChemotionExtendedToolsFollowTheSetting(t *testing.T) {
	e, _ := chemEnv(t)
	e.cfg.ChemotionExtendedTools = true
	conv := e.start(StartOptions{Empty: true})
	if n := len(conv.Chemotion().Tools()); n != 4 {
		t.Fatalf("%d tools", n)
	}
}

func TestChemotionRenderErrorMakesNoCard(t *testing.T) {
	e, _ := chemEnv(t, chemCall("chemotion_create_collection", map[string]any{}), fakeai.Turn{Content: "Oops."})
	conv := e.start(StartOptions{Text: "Make"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	for _, ev := range e.col.all() {
		if isCardAdded(ev) {
			t.Fatal("a refused render must not make a card")
		}
	}
	if e.runner.runCount() != 0 || !strings.Contains(e.requestsText(), "Error: ") {
		t.Fatalf("runs %d, requests %s", e.runner.runCount(), e.requestsText())
	}
}

func TestChemotionDestructiveNeverRunsAutomatically(t *testing.T) {
	for _, mode := range []string{"always", "readonly"} {
		e, _ := chemEnv(t, chemCall("chemotion_delete_collection", map[string]any{"name": "X", "confirm": true}), fakeai.Turn{Content: "Gone."})
		e.cfg.AutoRun = mode
		e.runner.readOnly = func(string) (bool, string, error) { return true, "", nil }
		conv := e.start(StartOptions{Text: "Delete X"})
		conv.Begin()
		ev, pos := e.col.waitFor(isCardAdded, 0)
		view := ev.(CardAdded).Card
		if view.Auto != "" || !view.Actions || view.Effect != "destructive" || view.AutoReason != DestructiveReason {
			t.Fatalf("%s: view = %+v", mode, view)
		}
		if e.runner.runCount() != 0 {
			t.Fatalf("%s: ran without confirmation", mode)
		}
		conv.cardList()[0].Run(view.Code)
		e.col.waitFor(isTurnEnded("done"), pos)
	}
}

func TestChemotionWriteAutoRunsInAlways(t *testing.T) {
	e, _ := chemEnv(t, chemCall("chemotion_create_collection", map[string]any{"name": "X"}), fakeai.Turn{Content: "Done."})
	e.cfg.AutoRun = "always"
	conv := e.start(StartOptions{Text: "Make X"})
	conv.Begin()
	ev, _ := e.col.waitFor(isCardAdded, 0)
	if ev.(CardAdded).Card.Auto != AutoAlways {
		t.Fatalf("view = %+v", ev.(CardAdded).Card)
	}
	e.col.waitFor(isTurnEnded("done"), 0)
	if e.runner.runCount() != 1 {
		t.Fatal("did not run")
	}
}

func TestChemotionReadAutoRunsInReadonlyWithoutTheCheck(t *testing.T) {
	e, _ := chemEnv(t, chemCall("chemotion_list_collections", map[string]any{}), fakeai.Turn{Content: "Listed."})
	e.cfg.AutoRun = "readonly"
	e.runner.readOnly = func(code string) (bool, string, error) { return false, "heuristic must not be asked", nil }
	conv := e.start(StartOptions{Text: "List"})
	conv.Begin()
	ev, _ := e.col.waitFor(isCardAdded, 0)
	if ev.(CardAdded).Card.Auto != AutoReadOnly {
		t.Fatalf("view = %+v", ev.(CardAdded).Card)
	}
	e.col.waitFor(isTurnEnded("done"), 0)
	if len(e.runner.checks) != 0 { // D1 (G20): trust the catalog's read
		t.Fatalf("checks = %v", e.runner.checks)
	}
}

func TestChemotionSkillModeIsUnchanged(t *testing.T) {
	for _, mode := range []string{"skill", "noCatalog", "listFails"} {
		e, cat := chemEnv(t, fakeai.Turn{Content: "Hi."})
		switch mode {
		case "skill":
			e.cfg.ChemotionTools = "skill"
		case "noCatalog":
			_ = os.Remove(filepath.Join(e.ws, chemmcp.Marker))
		case "listFails":
			cat.listErr = errors.New("kernel down")
		}
		conv := e.start(StartOptions{Text: "Hello"})
		if conv.Chemotion() != nil {
			t.Fatalf("%s: Chemotion() must be nil", mode)
		}
		conv.Begin()
		e.col.waitFor(isTurnEnded("done"), 0)
		for _, name := range toolNames(e.ai.Requests()[0]) {
			if strings.HasPrefix(name, "chemotion_") {
				t.Fatalf("%s: tool %s offered", mode, name)
			}
		}
		if strings.Contains(e.requestsText(), "chemotion_` tools") {
			t.Fatalf("%s: MCP prompt in skill mode", mode)
		}
	}
}

func TestChemotionFailedListingIsRemembered(t *testing.T) {
	e, cat := chemEnv(t, fakeai.Turn{Content: "Hi."})
	cat.listErr = errors.New("kernel down")
	if conv := e.start(StartOptions{Text: "Hello"}); conv.Chemotion() != nil {
		t.Fatal("Chemotion() must be nil after a failed listing")
	}
	// The next conversation does not wait for the broken catalog again (the UI thread lists).
	if e.app.chemotionFor(e.cfg, true) != nil || cat.listed != 1 {
		t.Fatalf("listed %d times, want 1", cat.listed)
	}
	// After ChemotionRetry it is tried again.
	old := ChemotionRetry
	ChemotionRetry = 0
	t.Cleanup(func() { ChemotionRetry = old })
	cat.listErr = nil
	if e.app.chemotionFor(e.cfg, true) == nil || cat.listed != 2 {
		t.Fatalf("listed %d times after the retry time, want 2", cat.listed)
	}
}

func TestChemotionNotebookTrainingAndReplay(t *testing.T) {
	e, _ := chemEnv(t, chemCall("chemotion_create_collection", map[string]any{"name": "X"}), fakeai.Turn{Content: "Done."})
	e.cfg.TrainingData = true
	conv := e.start(StartOptions{Text: "Make X"})
	conv.Begin()
	ev, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run(ev.(CardAdded).Card.Code)
	e.col.waitFor(isTurnEnded("done"), pos)

	saved := history.Load(conv.ID())
	if saved == nil || len(saved.Cards) != 1 {
		t.Fatalf("saved = %+v", saved)
	}
	ct := saved.Cards[0].ChemotionTool
	if ct == nil || ct.Name != "create_collection" || ct.Effect != "write" || ct.Arguments["name"] != "X" {
		t.Fatalf("record = %+v", saved.Cards[0])
	}
	raw, err := os.ReadFile(history.Path(conv.ID()))
	if err != nil || !strings.Contains(string(raw), `"chemotion_tool"`) {
		t.Fatalf("notebook lacks the tool metadata: %v", err)
	}
	view := ViewOf(saved.Cards[0], "")
	if view.ChemotionTool != "create_collection" || view.Effect != "write" || view.Tag != "chemotion · create_collection" ||
		!strings.Contains(view.Arguments, `"name":"X"`) {
		t.Fatalf("replayed view = %+v", view)
	}
	record := training.Load(conv.ID())
	if record == nil || len(record.Events) != 1 {
		t.Fatalf("training = %+v", record)
	}
	for _, event := range record.Events {
		if event.Tool != "chemotion_create_collection" || event.Target != "chemotion" {
			t.Fatalf("event = %+v", event)
		}
	}
}

// The catalog kernel is shared by every program on the JupyterLab: the App makes it once and never
// shuts it down (closing it broke other programs' calls; G17 review finding, kept in G18).
func TestChemotionCatalogIsSharedAndNotClosedWithTheApp(t *testing.T) {
	e, cat := chemEnv(t)
	made := 0
	e.deps.NewCatalog = func(config.Config, string) CatalogHandle { made++; return cat }
	e.start(StartOptions{Empty: true})
	e.start(StartOptions{Empty: true})
	if made != 1 {
		t.Fatalf("catalog made %d times", made)
	}
	e.app.Close(5_000_000_000)
	if cat.closed != 0 {
		t.Fatalf("closed %d", cat.closed)
	}
}

func TestDecideAutoByModeAndEffect(t *testing.T) {
	readOnly := func(ok bool) ReadOnlyFunc {
		return func(context.Context, string) (bool, string, error) { return ok, "writes", nil }
	}
	call := func(effect string) context.Context {
		return agent.WithChemotionCall(context.Background(), agent.ChemotionCall{Name: "x", Effect: effect})
	}
	cases := []struct {
		mode, effect string
		readOnly     bool
		auto, reason string
	}{
		{"off", "read", true, "", ""},
		{"off", "write", false, "", ""},
		{"off", "destructive", true, "", ""},
		{"readonly", "read", true, AutoReadOnly, ""},
		{"readonly", "read", false, AutoReadOnly, ""}, // D1 (G20): the catalog's read is trusted, the heuristic is not asked
		{"readonly", "write", false, "", WriteReason},
		{"readonly", "write", true, "", WriteReason}, // the catalog's effect wins over the heuristic
		{"readonly", "destructive", true, "", DestructiveReason},
		{"always", "read", true, AutoAlways, ""},
		{"always", "write", false, AutoAlways, ""},
		{"always", "destructive", true, "", DestructiveReason},
	}
	for _, c := range cases {
		auto, reason := DecideAuto(call(c.effect), c.mode, executor.TargetChemotion, "code", false, readOnly(c.readOnly))
		if auto != c.auto || reason != c.reason {
			t.Errorf("%s/%s/ro=%v: auto %q reason %q", c.mode, c.effect, c.readOnly, auto, reason)
		}
	}
	// the checker is not called for a read call, still for plain code
	calls := 0
	counting := func(context.Context, string) (bool, string, error) { calls++; return true, "", nil }
	for _, effect := range []string{"read", "write", "destructive"} {
		DecideAuto(call(effect), "readonly", executor.TargetChemotion, "code", false, counting)
	}
	if calls != 0 {
		t.Errorf("checker called %d times for chemotion calls", calls)
	}
	DecideAuto(context.Background(), "readonly", executor.TargetChemotion, "code", false, counting)
	if calls != 1 {
		t.Errorf("checker called %d times for plain code", calls)
	}
	// a guessed read (run_read_operation of an operation the catalog does not list) is not trusted
	guessed := agent.WithChemotionCall(context.Background(), agent.ChemotionCall{Name: "run_read_operation",
		Operation: "delete_everything", Effect: "read", Guessed: true})
	if auto, reason := DecideAuto(guessed, "readonly", executor.TargetChemotion, "code", false, readOnly(false)); auto != "" || reason == "" {
		t.Errorf("guessed read, heuristic says no: auto %q reason %q", auto, reason)
	}
	if auto, _ := DecideAuto(guessed, "readonly", executor.TargetChemotion, "code", false, readOnly(true)); auto != AutoReadOnly {
		t.Errorf("guessed read, heuristic says yes: auto %q", auto)
	}
	// plain code and a destructive effect on another target do not change anything
	if auto, _ := DecideAuto(context.Background(), "always", executor.TargetChemotion, "c", false, nil); auto != AutoAlways {
		t.Error("plain code in always")
	}
	if auto, _ := DecideAuto(call("destructive"), "always", executor.TargetJupyter, "c", false, nil); auto != AutoAlways {
		t.Error("the effect only counts for Chemotion code")
	}
}

// A slow catalog listing never blocks making a conversation (the UI thread) longer than ChemotionWait:
// that conversation uses the skill, the listing goes on in the background, later ones get the tools.
func TestChemotionSlowListingDoesNotBlock(t *testing.T) {
	e, cat := chemEnv(t)
	cat.gate = make(chan struct{})
	old := ChemotionWait
	ChemotionWait = 50 * time.Millisecond
	t.Cleanup(func() { ChemotionWait = old })
	start := time.Now()
	if conv := e.start(StartOptions{Empty: true}); conv.Chemotion() != nil {
		t.Fatal("tools offered before the listing finished")
	}
	if e.app.chemotionFor(e.cfg, true) != nil || time.Since(start) > 5*time.Second {
		t.Fatal("second conversation blocked or got tools early")
	}
	close(cat.gate)
	ChemotionWait = 10 * time.Second
	if e.app.chemotionFor(e.cfg, true) == nil {
		t.Fatal("no tools after the listing finished")
	}
	cat.mu.Lock()
	defer cat.mu.Unlock()
	if cat.listed != 1 {
		t.Fatalf("listed %d times, want 1 (one listing at a time)", cat.listed)
	}
}

// G19: run_*_operation cards are tagged with the delegated operation; the history cut is on in tool mode only.
func TestChemotionOperationCardTag(t *testing.T) {
	e, _ := chemEnv(t, fakeai.Turn{Content: "Hi."})
	conv := e.start(StartOptions{Text: "Hello"})
	call := agent.ChemotionCall{Name: "run_read_operation", Operation: "get_sample", Effect: "read",
		Arguments: map[string]any{"operation": "get_sample"}, Raw: `{"operation":"get_sample"}`}
	ctx := agent.WithChemotionCall(context.Background(), call)
	done := make(chan string, 1)
	go func() { done <- conv.Execute(ctx, "look", "result = 1\n", "chemotion", "chemotion_run_read_operation") }()
	ev, _ := e.col.waitFor(isCardAdded, 0)
	view := ev.(CardAdded).Card
	if view.ChemotionTool != "get_sample" || view.Tag != "chemotion · get_sample" || view.Tool != "chemotion_run_read_operation" ||
		view.Effect != "read" {
		t.Fatalf("view = %+v", view)
	}
	conv.cardList()[0].Reject("no")
	<-done
	if got := ChemotionLabel(agent.ChemotionCall{Name: "get_sample"}); got != "get_sample" {
		t.Fatalf("label %q", got)
	}
}

func TestHistoryTurnsByMode(t *testing.T) {
	if historyTurns(true) != 2 || historyTurns(false) != 0 {
		t.Fatalf("tool mode %d, skill mode %d", historyTurns(true), historyTurns(false))
	}
}
