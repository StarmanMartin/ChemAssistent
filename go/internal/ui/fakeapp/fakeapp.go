// Package fakeapp builds an app.App that needs no network, no keyring, no Jupyter server and no real
// state: a scripted OpenAI-compatible endpoint (fakeai), a fake code runner and throwaway
// config/state folders. The widget tests and the binary's -shot mode use it.
package fakeapp

import (
	"context"
	"encoding/json"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

// Env is a fake app with its fake AI.
type Env struct {
	App    *app.App
	AI     *fakeai.Server
	Runner *Runner
	Config config.Config

	mu     sync.Mutex
	events []app.AppEvent
}

// Runner is the fake code runner: every run succeeds with a small result unless Run is set.
type Runner struct {
	mu      sync.Mutex
	Runs    []executor.Request
	RunFunc func(ctx context.Context, req executor.Request) executor.Result
}

// Run records the request and answers.
func (r *Runner) Run(ctx context.Context, req executor.Request) executor.Result {
	r.mu.Lock()
	r.Runs = append(r.Runs, req)
	run := r.RunFunc
	r.mu.Unlock()
	if run != nil {
		return run(ctx, req)
	}
	return executor.Result{OK: true, Stdout: "hello\n", Result: json.RawMessage(`[{"name": "API-1", "amount": "5 mg", "url": "http://eln.test/mydb/collections/1/samples/1"}]`)}
}

// ReadOnly never clears code.
func (r *Runner) ReadOnly(context.Context, string) (bool, string, error) {
	return false, "the code is not checked in this fake", nil
}

// CloseChemotion does nothing.
func (r *Runner) CloseChemotion(context.Context) error { return nil }

// NotebookURL is a fake notebook.
func (r *Runner) NotebookURL() string { return "http://jupyter.test/lab/tree/analysis.ipynb" }

type checker struct{}

func (checker) ReadOnly(context.Context, string) (bool, string, error) { return false, "", nil }
func (checker) Close(context.Context) error                            { return nil }

// New makes the fake app below root: setenv (os.Setenv or t.Setenv) points HOME and the XDG/APPDATA
// folders into root so that history, jobs and exchange folders stay there. script is the AI's answers.
func New(root string, setenv func(key, value string), script ...fakeai.Turn) (*Env, error) {
	for key, dir := range map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state",
		"APPDATA": "appdata", "LOCALAPPDATA": "localappdata"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0o755); err != nil {
			return nil, err
		}
		setenv(key, path)
	}
	ws := filepath.Join(root, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(ws, "CHEMOTION_API.md"), []byte("# API\n"), 0o644); err != nil {
		return nil, err
	}
	e := &Env{AI: fakeai.New(script...), Runner: &Runner{}}
	e.Config = config.Config{URL: "http://eln.test", User: "u", Password: "p", VerifyTLS: true, AIURL: e.AI.URL(),
		AIToken: "tok", AIModel: "model-a", ExecutionTimeout: 300, AutoRun: "off", Agent: "api",
		JupyterURL: "http://jupyter.test", JupyterToken: "t", JupyterFolder: "ChemAssistent", JupyterVerifyTLS: true,
		PromptWidth: 640}
	deps := app.Deps{
		LoadConfig: func() (config.Config, error) { return e.Config, nil },
		RawConfig: func() *config.RawConfig {
			m := config.Example()
			m.Set("ai_url", e.Config.AIURL)
			m.Set("ai_token", "tok")
			m.Set("ai_model", e.Config.AIModel)
			return &config.RawConfig{Map: m}
		},
		NewRunner: func(config.Config, executor.ConversationInfo, executor.Options) (app.Runner, error) {
			return e.Runner, nil
		},
		NewChecker: func(config.Config) app.Checker { return checker{} },
		ModelInfos: func(context.Context, string, string) (map[string]agent.ModelInfo, error) {
			return map[string]agent.ModelInfo{"model-a": {}, "model-b": {}, "gpt-big": {}, "text-embedding-3": {}}, nil
		},
		ServerVersion: func(context.Context, string, bool) (string, error) { return "", os.ErrNotExist },
		ListTags:      func(context.Context) ([]string, error) { return nil, os.ErrNotExist },
		InstalledTag:  func() string { return "v401.1.1" },
		Workspace:     ws,
		Jobs:          jobs.New(nil, nil),
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	e.App = app.NewApp(deps, func(ev app.AppEvent) {
		e.mu.Lock()
		e.events = append(e.events, ev)
		e.mu.Unlock()
	})
	return e, nil
}

// AppEvents are the App's events so far.
func (e *Env) AppEvents() []app.AppEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]app.AppEvent(nil), e.events...)
}

// Close stops the app and the fake AI.
func (e *Env) Close() {
	e.App.Close(5 * time.Second)
	e.AI.Close()
}

// SeedHistory saves a short conversation so that the prompt lists it and it can be continued.
func (e *Env) SeedHistory(id, title string, pairs ...string) error {
	var messages []map[string]any
	for i, text := range pairs {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, map[string]any{"role": role, "content": text})
	}
	return history.Save(id, title, e.Config.AIModel, messages, nil, "api", "")
}

// SeedHistoryWithCards is SeedHistory plus code cards (their Turn places them after that many user
// messages), saved the way the app saves a conversation, so that continuing it replays the cards.
func (e *Env) SeedHistoryWithCards(id, title string, cards []notebook.Card, pairs ...string) error {
	var messages []map[string]any
	for i, text := range pairs {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, map[string]any{"role": role, "content": text})
	}
	_, err := history.SaveWith(id, title, e.Config.AIModel, messages, nil, "api", "", history.Extras{Cards: cards})
	return err
}

// ReplayCards are three sample cards for SeedHistoryWithCards: one that ran with a result, one that was
// rejected and one that failed.
func ReplayCards() []notebook.Card {
	t, f := true, false
	d := 0.9
	return []notebook.Card{
		{Number: 1, Turn: 1, Purpose: "List the last three reactions", RawPurpose: "List the last three reactions", Target: "chemotion",
			Language: "python", Time: "10:15:02", State: "done", Status: "Ran in 0.9 s.", Decision: "run", DurationS: &d, OK: &t,
			Code: "result = [r.short_label for r in reactions[:3]]", Stdout: "3 reactions\n",
			Result: json.RawMessage(`[{"short_label": "API-R51", "url": "http://eln.test/r/51"}, {"short_label": "API-R52", "url": "http://eln.test/r/52"}]`)},
		{Number: 2, Turn: 1, Purpose: "Delete the old samples", RawPurpose: "Delete the old samples", Target: "chemotion",
			Language: "python", Time: "10:15:20", State: "rejected", Status: "Rejected: not now. The code did not run.", Decision: "rejected",
			Code: "for s in old: s.delete()"},
		{Number: 3, Turn: 1, Purpose: "Compute the yields", RawPurpose: "Compute the yields", Target: "chemotion",
			Language: "python", Time: "10:15:40", State: "failed", Status: "Failed after 0.2 s.", Decision: "run", OK: &f,
			Code: "result = {'API-R51': 0.82}", Error: "KeyError: 'API-R52'\n"},
	}
}
