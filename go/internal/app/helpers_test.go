package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

const wait = 10 * time.Second

// collector records a conversation's events.
type collector struct {
	t      *testing.T
	mu     sync.Mutex
	events []Event
	cond   *sync.Cond
}

func newCollector(t *testing.T) *collector {
	c := &collector{t: t}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *collector) sink(e Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
	c.cond.Broadcast()
}

func (c *collector) all() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events...)
}

// waitFor returns the first event after `from` that match accepts.
func (c *collector) waitFor(match func(Event) bool, from int) (Event, int) {
	c.t.Helper()
	deadline := time.Now().Add(wait)
	timer := time.AfterFunc(wait, func() { c.cond.Broadcast() })
	defer timer.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		for i := from; i < len(c.events); i++ {
			if match(c.events[i]) {
				return c.events[i], i + 1
			}
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("timed out waiting for an event; got %v", describe(c.events))
		}
		c.cond.Wait()
	}
}

func describe(events []Event) []string {
	var out []string
	for _, e := range events {
		b, _ := json.Marshal(e)
		out = append(out, fmt.Sprintf("%T%s", e, b))
	}
	return out
}

func isTurnEnded(outcome string) func(Event) bool {
	return func(e Event) bool {
		t, ok := e.(TurnEnded)
		return ok && (outcome == "" || t.Outcome == outcome)
	}
}

func isCardAdded(e Event) bool { _, ok := e.(CardAdded); return ok }

func (c *collector) notes() []Note {
	var out []Note
	for _, e := range c.all() {
		if n, ok := e.(Note); ok {
			out = append(out, n)
		}
	}
	return out
}

func (c *collector) noteTexts() []string {
	var out []string
	for _, n := range c.notes() {
		out = append(out, n.Text)
	}
	return out
}

func (c *collector) answer() string {
	var b strings.Builder
	for _, e := range c.all() {
		if t, ok := e.(Text); ok {
			b.WriteString(t.Delta)
		}
	}
	return b.String()
}

// fakeRunner is the Runner: it records the runs and answers with run.
type fakeRunner struct {
	mu        sync.Mutex
	runs      []executor.Request
	run       func(ctx context.Context, req executor.Request) executor.Result
	readOnly  func(code string) (bool, string, error)
	checks    []string
	closed    chan struct{}
	notebook  string
	closeOnce sync.Once
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{closed: make(chan struct{}), notebook: "http://jupyter.test/lab/tree/x.ipynb"}
}

func (f *fakeRunner) Run(ctx context.Context, req executor.Request) executor.Result {
	f.mu.Lock()
	f.runs = append(f.runs, req)
	run := f.run
	f.mu.Unlock()
	if run != nil {
		return run(ctx, req)
	}
	return executor.Result{OK: true, Stdout: "hello\n", Result: json.RawMessage(`{"id": 1}`)}
}

func (f *fakeRunner) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	f.mu.Lock()
	f.checks = append(f.checks, code)
	check := f.readOnly
	f.mu.Unlock()
	if check != nil {
		return check(code)
	}
	return false, "the code is not checked in this test", nil
}

func (f *fakeRunner) CloseChemotion(ctx context.Context) error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeRunner) NotebookURL() string { return f.notebook }

func (f *fakeRunner) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

// env is one test's app, fake AI, runner and event collector.
type env struct {
	t      *testing.T
	ai     *fakeai.Server
	app    *App
	runner *fakeRunner
	col    *collector
	cfg    config.Config
	ws     string
	events []AppEvent
	emu    sync.Mutex
	deps   Deps
}

func newEnv(t *testing.T, script ...fakeai.Turn) *env {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ai := fakeai.New(script...)
	t.Cleanup(ai.Close)
	ws := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "CHEMOTION_API.md"), []byte("# API\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ai: ai, runner: newFakeRunner(), col: newCollector(t), ws: ws}
	e.cfg = config.Config{URL: "http://eln.test", User: "u", Password: "p", VerifyTLS: true, AIURL: ai.URL(), AIToken: "tok",
		AIModel: "model-a", ExecutionTimeout: 300, AutoRun: "off", Agent: "api", JupyterURL: "http://jupyter.test",
		JupyterToken: "t", JupyterFolder: "ChemAssistent", JupyterVerifyTLS: true, PromptWidth: 560}
	e.deps = Deps{
		LoadConfig: func() (config.Config, error) { return e.cfg, nil },
		RawConfig: func() *config.RawConfig {
			m := config.Example()
			m.Set("ai_url", e.cfg.AIURL)
			m.Set("ai_token", "tok")
			m.Set("ai_model", e.cfg.AIModel)
			return &config.RawConfig{Map: m}
		},
		NewRunner: func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error) {
			if !cfg.Jupyter() {
				return nil, executor.ErrJupyterRequired
			}
			return e.runner, nil
		},
		NewChecker:    func(config.Config) Checker { return fakeChecker{} },
		ModelInfos:    nil,
		ServerVersion: func(context.Context, string, bool) (string, error) { return "", os.ErrNotExist },
		ListTags:      func(context.Context) ([]string, error) { return nil, os.ErrNotExist },
		InstalledTag:  func() string { return "v401.1.1" },
		Workspace:     ws,
		Jobs:          jobs.New(nil, nil),
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return e
}

type fakeChecker struct{}

func (fakeChecker) ReadOnly(context.Context, string) (bool, string, error) { return false, "", nil }
func (fakeChecker) Close(context.Context) error                            { return nil }

// start creates the app (once) and starts a conversation.
func (e *env) start(o StartOptions) *Conversation {
	e.t.Helper()
	if e.app == nil {
		e.app = NewApp(e.deps, func(ev AppEvent) {
			e.emu.Lock()
			e.events = append(e.events, ev)
			e.emu.Unlock()
		})
		e.t.Cleanup(func() { e.app.Close(5 * time.Second) })
	}
	conv, err := e.app.NewConversation(o, e.col.sink)
	if err != nil {
		e.t.Fatal(err)
	}
	return conv
}

func (e *env) appEvents() []AppEvent {
	e.emu.Lock()
	defer e.emu.Unlock()
	return append([]AppEvent(nil), e.events...)
}

func toolTurn(purpose, code string) fakeai.Turn {
	return fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": purpose, "code": code}}}}
}

func (e *env) requestsText() string {
	b, _ := json.Marshal(e.ai.Requests())
	return string(b)
}

func mkdirAll(dir string) error   { return os.MkdirAll(dir, 0o755) }
func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) }
func exists(p string) bool        { _, err := os.Stat(p); return err == nil }

// waitNote waits for a note with this text.
func (c *collector) waitNote(text string) {
	c.t.Helper()
	c.waitFor(func(e Event) bool { n, ok := e.(Note); return ok && n.Text == text }, 0)
}
