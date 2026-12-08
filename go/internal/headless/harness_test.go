package headless

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

const wait = 15 * time.Second

// fakeRunner is a Runner with scripted results.
type fakeRunner struct {
	mu         sync.Mutex
	id         string
	requests   []executor.Request
	run        func(req executor.Request) executor.Result
	readOnly   func(code string) (bool, error)
	closed     bool
	removed    bool
	timeouts   []int
	loadConfig func() (config.Config, error)
}

func (f *fakeRunner) Run(ctx context.Context, req executor.Request) executor.Result {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	run := f.run
	if f.loadConfig != nil { // run_code: the timeout goes through it
		c, _ := f.loadConfig()
		f.timeouts = append(f.timeouts, c.ExecutionTimeout)
	}
	f.mu.Unlock()
	if run != nil {
		return run(req)
	}
	return executor.Result{OK: true, Stdout: "hello\n", Result: json.RawMessage(`{"n": 1}`)}
}

func (f *fakeRunner) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	if f.readOnly != nil {
		ok, err := f.readOnly(code)
		return ok, "", err
	}
	return strings.Contains(code, "get_"), "", nil
}

func (f *fakeRunner) NotebookURL() string {
	return "http://jupyter.test/lab/tree/" + f.id + "/analysis.ipynb"
}

func (f *fakeRunner) Close(ctx context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeRunner) RemoveFolder(ctx context.Context) error {
	f.mu.Lock()
	f.removed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeRunner) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type message struct {
	raw map[string]json.RawMessage
}

func (m message) has(key string) bool { _, ok := m.raw[key]; return ok }
func (m message) str(key string) string {
	var s string
	_ = json.Unmarshal(m.raw[key], &s)
	return s
}
func (m message) num(key string) int {
	var n int
	_ = json.Unmarshal(m.raw[key], &n)
	return n
}
func (m message) boolean(key string) bool {
	var b bool
	_ = json.Unmarshal(m.raw[key], &b)
	return b
}
func (m message) into(key string, v any) {
	if err := json.Unmarshal(m.raw[key], v); err != nil {
		panic(fmt.Sprintf("%s: %v in %s", key, err, m.raw[key]))
	}
}

// result decodes the "result" object.
func (m message) result() map[string]json.RawMessage {
	var r map[string]json.RawMessage
	m.into("result", &r)
	return r
}

func (m message) errKind() string {
	var e struct{ Kind string }
	if m.has("error") {
		m.into("error", &e)
	}
	return e.Kind
}

func (m message) errMessage() string {
	var e struct{ Message string }
	if m.has("error") {
		m.into("error", &e)
	}
	return e.Message
}

// harness drives a Server through pipes.
type harness struct {
	t       *testing.T
	srv     *Server
	in      *io.PipeWriter
	lines   chan message
	events  []message
	exit    chan int
	runners []*fakeRunner
	nextID  int
	ai      *fakeai.Server

	installs  []settingsform.InstallOptions
	workspace string
	elnErr    error
	eln       string
	tags      []string
	runnerFn  func(r *fakeRunner)
	// withCatalog: Install puts the catalog marker (docs/mcp/min_tools.json) into the workspace; catalog serves it.
	withCatalog bool
	catalog     *fakeCatalog
}

func newHarness(t *testing.T, turns ...fakeai.Turn) *harness {
	t.Helper()
	h := &harness{t: t, lines: make(chan message, 1000), exit: make(chan int, 1), eln: "4.0.1",
		tags: []string{"v312.0.1", "v401.1.1", "v402.0.1"}, workspace: filepath.Join(t.TempDir(), "workspace")}
	h.ai = fakeai.New(turns...)
	t.Cleanup(h.ai.Close)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv(config.PasswordEnv, "")
	deps := Deps{
		Version:   "test",
		SkillsDir: "",
		ServerELN: func(ctx context.Context, url string, verifyTLS bool) (string, error) { return h.eln, h.elnErr },
		ListTags:  func(ctx context.Context, cfg config.Config) ([]string, error) { return h.tags, nil },
		Install: func(ctx context.Context, o settingsform.InstallOptions) (bool, string) {
			h.installs = append(h.installs, o)
			must(os.MkdirAll(filepath.Join(o.Workspace, "chemotionapi", "skills"), 0o755))
			must(os.WriteFile(filepath.Join(o.Workspace, "CHEMOTION_API.md"), []byte("# API\n"), 0o644))
			must(os.WriteFile(filepath.Join(o.Workspace, "chemotionapi.tag"), []byte(o.Tag+"\n"), 0o644))
			if h.withCatalog {
				must(os.MkdirAll(filepath.Join(o.Workspace, "chemotionapi", "docs", "mcp"), 0o755))
				must(os.WriteFile(filepath.Join(o.Workspace, chemmcp.Marker), []byte("[]"), 0o644))
			}
			return true, "ok"
		},
		NewRunner: func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error) {
			r := &fakeRunner{id: info.ID}
			r.loadConfig = opts.LoadConfig
			if h.runnerFn != nil {
				h.runnerFn(r)
			}
			h.runners = append(h.runners, r)
			return r, nil
		},
		NewChecker: func(cfg config.Config) Checker { return nopChecker{} },
		NewCatalog: func(cfg config.Config, tag string) chemmcp.Source {
			if h.catalog == nil {
				h.catalog = &fakeCatalog{}
			}
			h.catalog.tags = append(h.catalog.tags, tag)
			return h.catalog
		},
	}
	pr, pw := io.Pipe()
	outR, outW := io.Pipe()
	h.in = pw
	h.srv = NewServer(deps, outW)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(sc.Bytes(), &raw); err != nil {
				t.Errorf("stdout line is not JSON: %q", sc.Text())
				continue
			}
			h.lines <- message{raw}
		}
	}()
	go func() { h.exit <- h.srv.Run(context.Background(), pr); outW.Close() }()
	t.Cleanup(func() { pw.Close() })
	return h
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// fakeCatalog is a chemmcp.Source with 2 minimum tools and 1 extended one.
type fakeCatalog struct {
	tags   []string
	lists  int
	closed int
}

func (f *fakeCatalog) ListTools(ctx context.Context) ([]chemmcp.Tool, error) {
	f.lists++
	return []chemmcp.Tool{{Name: "get_sample", Effect: "read"}, {Name: "update_sample", Effect: "write"},
		{Name: "admin_users", Effect: "destructive", Extended: true}}, nil
}

func (f *fakeCatalog) RenderTool(ctx context.Context, name string, args map[string]any, extended bool) (string, error) {
	return "result = None\n", nil
}

func (f *fakeCatalog) Close(ctx context.Context) error { f.closed++; return nil }

type nopChecker struct{}

func (nopChecker) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	return strings.Contains(code, "get_"), "", nil
}
func (nopChecker) Close(ctx context.Context) error { return nil }

// config is a complete config object for start.
func (h *harness) config(extra map[string]any) map[string]any {
	c := map[string]any{"url": "http://eln.test", "user": "u", "password": "p", "ai_url": h.ai.URL(), "ai_token": "tok",
		"ai_model": "fake", "jupyter_url": "http://127.0.0.1:1", "jupyter_token": "t"}
	for k, v := range extra {
		c[k] = v
	}
	return c
}

func (h *harness) send(method string, params any) int {
	h.t.Helper()
	h.nextID++
	raw, err := json.Marshal(map[string]any{"id": h.nextID, "method": method, "params": params})
	if err != nil {
		h.t.Fatal(err)
	}
	h.write(raw)
	return h.nextID
}

func (h *harness) write(raw []byte) {
	h.t.Helper()
	if _, err := h.in.Write(append(raw, '\n')); err != nil {
		h.t.Fatal(err)
	}
}

// next returns the next line (an event or a response).
func (h *harness) next() message {
	h.t.Helper()
	select {
	case m := <-h.lines:
		return m
	case <-time.After(wait):
		h.t.Fatal("timed out waiting for a protocol line")
		return message{}
	}
}

// response reads lines until the answer to id; events on the way are kept in h.events and approval
// events are answered by `onApprove` (nil: not read).
func (h *harness) response(id int, onApprove func(message) bool) message {
	h.t.Helper()
	for {
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			if m.str("event") == "approve" && onApprove != nil {
				h.answer(m.num("request"), onApprove(m))
			}
			continue
		}
		if m.num("id") == id {
			return m
		}
		h.t.Fatalf("unexpected response %v while waiting for %d", m.raw, id)
	}
}

func (h *harness) answer(request int, ok bool) {
	raw, _ := json.Marshal(map[string]any{"method": "approve", "params": map[string]any{"request": request, "ok": ok}})
	h.write(raw)
}

// call sends a request and returns its response (approvals run through onApprove).
func (h *harness) call(method string, params any, onApprove func(message) bool) message {
	h.t.Helper()
	return h.response(h.send(method, params), onApprove)
}

func (h *harness) mustOK(m message) map[string]json.RawMessage {
	h.t.Helper()
	if m.has("error") {
		h.t.Fatalf("error response: %s: %s", m.errKind(), m.errMessage())
	}
	return m.result()
}

// start starts with a hand-made workspace unless the test wants the install path.
func (h *harness) start(extra map[string]any, params map[string]any) message {
	h.t.Helper()
	p := map[string]any{"config": h.config(extra), "report_bugs": false, "jupyter": true, "exchange_dir": filepath.Join(h.t.TempDir(), "x"),
		"api_tag": nil, "workspace": h.workspace, "check_version": true}
	for k, v := range params {
		p[k] = v
	}
	return h.call("start", p, nil)
}

func (h *harness) newConversation() (id, exchange string) {
	h.t.Helper()
	r := h.mustOK(h.call("new_conversation", map[string]any{"extra_body": map[string]any{"cache": map[string]any{"no-cache": true}}, "report_origin": "x"}, nil))
	_ = json.Unmarshal(r["conversation"], &id)
	_ = json.Unmarshal(r["exchange"], &exchange)
	return
}

func (h *harness) eventsOf(name string) []message {
	var out []message
	for _, e := range h.events {
		if e.str("event") == name {
			out = append(out, e)
		}
	}
	return out
}

func (h *harness) waitExit() int {
	h.t.Helper()
	select {
	case code := <-h.exit:
		return code
	case <-time.After(wait):
		h.t.Fatal("the server did not exit")
		return -1
	}
}

type (
	executorRequest = executor.Request
	executorResult  = executor.Result
)
