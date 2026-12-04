package executor

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

type answerCase struct {
	Name     string          `json:"name"`
	Target   string          `json:"target"`
	Original string          `json:"original"`
	Code     string          `json:"code"`
	OK       bool            `json:"ok"`
	Stdout   string          `json:"stdout"`
	Error    string          `json:"error"`
	Result   json.RawMessage `json:"result"`
	Outcome  struct {
		NewKernel   bool     `json:"new_kernel"`
		Job         string   `json:"job"`
		NotebookURL string   `json:"notebook_url"`
		Figures     []string `json:"figures"`
		Saved       []string `json:"saved"`
		Uploaded    []string `json:"uploaded"`
		Downloaded  []string `json:"downloaded"`
		Notes       []string `json:"notes"`
	} `json:"outcome"`
	Expect string `json:"expect"`
}

type fixture struct {
	Answers []answerCase `json:"answers"`
	Rejects []struct {
		Noun   string `json:"noun"`
		Reason string `json:"reason"`
		Expect string `json:"expect"`
	} `json:"rejects"`
}

func loadFixture(t *testing.T) fixture {
	t.Helper()
	data, err := os.ReadFile("testdata/answers.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The answers equal what app.py's RequestCard._answer_text wrote (testdata/make_answers.py), except
// the closing sentence: G10 removed the result panel, so the fixture (regenerated on purpose) ends
// "The user sees this output under the code in the conversation." (the clipped long cases changed
// with it, they keep the end of the text).
func TestAnswerTextEqualsPython(t *testing.T) {
	for _, c := range loadFixture(t).Answers {
		t.Run(c.Name, func(t *testing.T) {
			req := Request{Code: c.Code, Target: c.Target}
			if c.Original != c.Code {
				req.OriginalCode = c.Original
			}
			res := Result{OK: c.OK, Stdout: c.Stdout, Error: c.Error, NewKernel: c.Outcome.NewKernel, Job: c.Outcome.Job,
				NotebookURL: c.Outcome.NotebookURL, Figures: c.Outcome.Figures, Saved: c.Outcome.Saved,
				Uploaded: c.Outcome.Uploaded, Downloaded: c.Outcome.Downloaded, Notes: c.Outcome.Notes}
			if c.Target == TargetChemotion {
				res.Result = c.Result
			} else if string(c.Result) != "null" {
				var s string
				if err := json.Unmarshal(c.Result, &s); err != nil {
					t.Fatal(err)
				}
				res.Value, res.HasValue = s, true
			}
			if got := AnswerText(req, res); got != c.Expect {
				t.Fatalf("answer differs\n got: %q\nwant: %q", got, c.Expect)
			}
		})
	}
}

func TestRejectedTextEqualsPython(t *testing.T) {
	nouns := map[string]string{"code": TargetChemotion, "tool call": TargetMCP, "change": TargetMCPAdd}
	for _, r := range loadFixture(t).Rejects {
		if got := RejectedText(nouns[r.Noun], r.Reason); got != r.Expect {
			t.Errorf("%s/%q: got %q want %q", r.Noun, r.Reason, got, r.Expect)
		}
	}
	if got := RejectedText(TargetJob, "  spaced \n"); !strings.HasSuffix(got, "Reason: spaced") {
		t.Errorf("reason not stripped: %q", got)
	}
}

func TestPyDumps(t *testing.T) {
	cases := map[string]string{
		`{"b":1,"a":[1,2.50,{"x":null}],"e":{},"l":[]}`: "{\n \"b\": 1,\n \"a\": [\n  1,\n  2.50,\n  {\n   \"x\": null\n  }\n ],\n \"e\": {},\n \"l\": []\n}",
		`"\u00e9\u2028<&>"`:                             "\"é\u2028<&>\"",
		`[true,false]`:                                  "[\n true,\n false\n]",
		`12345678901234567890`:                          "12345678901234567890",
		`{"k\"q":"line\nbreak"}`:                        "{\n \"k\\\"q\": \"line\\nbreak\"\n}",
	}
	for in, want := range cases {
		got, err := pyDumps([]byte(in))
		if err != nil || got != want {
			t.Errorf("%s: got %q (%v), want %q", in, got, err, want)
		}
	}
	if _, err := pyDumps([]byte(`{"a":1} x`)); err == nil {
		t.Error("trailing data accepted")
	}
	if _, err := pyDumps([]byte(`{"a":`)); err == nil {
		t.Error("truncated JSON accepted")
	}
}

func TestFreeName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x")
	first := FreeName(dir, "figure_%d.png")
	if filepath.Base(first) != "figure_1.png" {
		t.Fatal(first)
	}
	_ = os.WriteFile(first, nil, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "figure_2.png"), nil, 0o600)
	if got := filepath.Base(FreeName(dir, "figure_%d.png")); got != "figure_3.png" {
		t.Fatal(got)
	}
}

func TestNewRequiresJupyter(t *testing.T) {
	_, err := New(config.Config{}, ConversationInfo{ID: "c"}, Options{})
	if !errors.Is(err, ErrJupyterRequired) {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{"JupyterLab is required", "settings", "token or password"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("text lacks %q: %s", want, err)
		}
	}
	if _, err := New(config.Config{JupyterURL: "http://localhost:1", JupyterFolder: "F"}, ConversationInfo{ID: "c", ExchangeDir: t.TempDir()}, Options{}); err != nil {
		t.Fatal(err)
	}
}

// --- fakes ---------------------------------------------------------------------------

type fakeRuntime struct {
	mu       sync.Mutex
	requests []kernel.Request
	result   kernel.Result
	readOnly bool
	closed   bool
}

func (f *fakeRuntime) Run(_ context.Context, req kernel.Request) kernel.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return f.result
}
func (f *fakeRuntime) ReadOnly(context.Context, string) (bool, string, error) {
	return f.readOnly, "reason", nil
}
func (f *fakeRuntime) Close(context.Context) error { f.closed = true; return nil }

type fakeAnalysis struct {
	run        *jupyter.RunOutcome
	err        error
	up, down   []string
	downNotes  []string
	marked     []string
	closed     bool
	calls      []string
	runTimeout time.Duration
}

func (f *fakeAnalysis) Run(_ context.Context, code, purpose string, timeout time.Duration) (*jupyter.RunOutcome, error) {
	f.calls = append(f.calls, "run:"+code)
	f.runTimeout = timeout
	return f.run, f.err
}
func (f *fakeAnalysis) SyncUp(context.Context) (jupyter.SyncResult, error) {
	f.calls = append(f.calls, "up")
	return jupyter.SyncResult{Files: f.up}, nil
}
func (f *fakeAnalysis) SyncDown(context.Context) (jupyter.SyncResult, error) {
	f.calls = append(f.calls, "down")
	return jupyter.SyncResult{Files: f.down, Notes: f.downNotes}, nil
}
func (f *fakeAnalysis) MarkLocal(files []string) error {
	f.marked = append(f.marked, files...)
	return nil
}
func (f *fakeAnalysis) Close(context.Context) error { f.closed = true; return nil }

func newFake(t *testing.T, opts Options) (*Executor, *fakeRuntime, *fakeAnalysis) {
	t.Helper()
	cfg := config.Config{URL: "http://eln", User: "u", Password: "pw", ChemotionToken: "tok", VerifyTLS: true,
		ExecutionTimeout: 42, RestartWait: 3, JupyterURL: "http://localhost:1", JupyterFolder: "F"}
	e, err := New(cfg, ConversationInfo{ID: "conv", ExchangeDir: filepath.Join(t.TempDir(), "ex")}, opts)
	if err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{result: kernel.Result{OK: true, Result: json.RawMessage("null")}}
	ana := &fakeAnalysis{}
	e.ana = ana
	e.lock = &sync.Mutex{}
	e.ensureFolder = func(context.Context) error { return nil }
	e.newRuntime = func(context.Context, config.Config) (runtime, string, error) { return rt, "/srv/F/conv", nil }
	return e, rt, ana
}

func TestChemotionRunSavesTheResultAndSyncs(t *testing.T) {
	e, rt, ana := newFake(t, Options{})
	rt.result = kernel.Result{OK: true, Stdout: "hi\n", Result: json.RawMessage(`{"n":[1,"é"]}`)}
	ana.up, ana.down = []string{"in.csv"}, []string{"out.csv"}
	got := e.Execute(context.Background(), "p", "result = 1", "chemotion", "")
	for _, want := range []string{"The code ran successfully.", "Printed output:\nhi", "result = {\n \"n\": [\n  1,\n  \"é\"\n ]\n}",
		"Saved in `exchange`: chemotion_result_1.json", "Sent from `exchange` to JupyterLab: in.csv",
		"New or changed in `exchange` from JupyterLab: out.csv", "The user sees this output under the code in the conversation."} {
		if !strings.Contains(got, want) {
			t.Errorf("answer lacks %q:\n%s", want, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(e.local, "chemotion_result_1.json"))
	if err != nil || string(data) != "{\n \"n\": [\n  1,\n  \"é\"\n ]\n}" {
		t.Errorf("saved file: %q %v", data, err)
	}
	if want := []string{"up", "down"}; !reflect.DeepEqual(ana.calls, want) {
		t.Errorf("calls %v", ana.calls)
	}
	r := rt.requests[0]
	if r.URL != "http://eln" || r.User != "u" || r.Password != "pw" || r.Token != "tok" || !r.VerifyTLS ||
		r.Code != "result = 1" || r.Exchange != "/srv/F/conv" || r.Timeout != 42*time.Second {
		t.Errorf("kernel request %+v", r)
	}
	// A second run: the next free name; no result: nothing saved.
	e.Execute(context.Background(), "p", "result = 2", "chemotion", "")
	if _, err := os.Stat(filepath.Join(e.local, "chemotion_result_2.json")); err != nil {
		t.Error(err)
	}
	rt.result = kernel.Result{OK: true, Result: json.RawMessage("null")}
	got = e.Execute(context.Background(), "p", "x", "chemotion", "")
	if !strings.Contains(got, "`result` was not set.") || strings.Contains(got, "Saved in") {
		t.Errorf("no-result answer: %s", got)
	}
}

func TestChemotionFailureAndNewKernel(t *testing.T) {
	e, rt, _ := newFake(t, Options{})
	rt.result = kernel.Result{Error: "Stopped after 42 s (execution_timeout).", NewKernel: true, Result: json.RawMessage("null")}
	got := e.Execute(context.Background(), "p", "while True: pass", "chemotion", "")
	want := "The JupyterLab kernel is new (restarted): variables of earlier runs are gone.\n\nThe code failed:\nStopped after 42 s (execution_timeout).\n\nThe user sees this output under the code in the conversation."
	if got != want {
		t.Errorf("got %q", got)
	}
}

func TestDeciderEditRejectAndStop(t *testing.T) {
	var seen []Request
	e, rt, _ := newFake(t, Options{Decide: func(_ context.Context, req Request) Decision {
		seen = append(seen, req)
		switch req.Code {
		case "reject":
			return Decision{Answer: RejectedText(req.Target, "no")}
		case "silent":
			return Decision{}
		case "edit":
			return Decision{Run: true, Code: "edited"}
		}
		return Decision{Run: true}
	}})
	if got := e.Execute(context.Background(), "p", "reject", "chemotion", ""); got != "The user rejected the code; it did not run. Reason: no" {
		t.Error(got)
	}
	if got := e.Execute(context.Background(), "p", "silent", "chemotion", ""); got != NotApprovedText {
		t.Error(got)
	}
	got := e.Execute(context.Background(), "p", "edit", "chemotion", "")
	if !strings.Contains(got, "The user edited the code before running it. This code ran:\n```python\nedited\n```") {
		t.Error(got)
	}
	if rt.requests[0].Code != "edited" || len(rt.requests) != 1 {
		t.Errorf("ran %+v", rt.requests)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := e.Execute(ctx, "p", "go", "chemotion", ""); got != StoppedText {
		t.Error(got)
	}
	if len(rt.requests) != 1 {
		t.Error("ran after cancel")
	}
}

func TestJupyterRunSavesFigures(t *testing.T) {
	e, _, ana := newFake(t, Options{})
	png := base64.StdEncoding.EncodeToString([]byte("PNGDATA"))
	ana.run = &jupyter.RunOutcome{Outcome: &jupyter.Outcome{OK: true, Stdout: "out", Result: "3", HasResult: true, Images: []string{png, "!!bad!!", png}},
		Uploaded: []string{"u.csv"}, NewKernel: true, NotebookURL: "http://j/nb"}
	got := e.Execute(context.Background(), "p", "1+2", "jupyter", "")
	for _, want := range []string{"The JupyterLab kernel is new (restarted)", "The code ran successfully.", "Printed output:\nout",
		"Value of the last expression: 3", "Figures the user saw, saved in `exchange`: figure_1.png, figure_2.png",
		"Sent from `exchange` to JupyterLab: u.csv"} {
		if !strings.Contains(got, want) {
			t.Errorf("answer lacks %q:\n%s", want, got)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(e.local, "figure_2.png")); string(data) != "PNGDATA" {
		t.Error("figure not saved")
	}
	if len(ana.marked) != 2 || ana.runTimeout != 42*time.Second {
		t.Errorf("marked %v timeout %v", ana.marked, ana.runTimeout)
	}
	res := e.Run(context.Background(), Request{Code: "x", Target: TargetJupyter})
	if res.NotebookURL != "http://j/nb" || res.Exchange != e.local || len(res.Images) != 3 {
		t.Errorf("result %+v", res)
	}
	if files := res.ExchangedFiles(); len(files) != 3 || !strings.HasSuffix(files[0], "figure_3.png") {
		t.Errorf("files %v", files)
	}
	// An error of the bridge is the answer.
	ana.err = &jupyter.JupyterError{Message: "JupyterLab is not reachable"}
	if got := e.Execute(context.Background(), "p", "x", "jupyter", ""); got != "The code failed:\nJupyterLab is not reachable\n\nThe user sees this output under the code in the conversation." {
		t.Error(got)
	}
}

func TestJobsAndMCPTargets(t *testing.T) {
	e, _, _ := newFake(t, Options{})
	if got := e.Execute(context.Background(), "p", "x", "job", ""); !strings.Contains(got, "Background jobs are not available here.") {
		t.Error(got)
	}
	want := "The tool call failed:\nThe headless interface cannot run 'mcp' code.\n\nThe user sees this output under the code in the conversation."
	if got := e.Execute(context.Background(), "p", "{}", "mcp", "mcp__s__t"); got != want {
		t.Errorf("mcp: %q", got)
	}
	if got := e.Execute(context.Background(), "p", "{}", "mcp-add", ""); got != "Failed: The headless interface cannot run 'mcp-add' code." {
		t.Errorf("mcp-add: %q", got)
	}
}

type fakeChecker struct {
	readOnly bool
	calls    int
}

func (f *fakeChecker) ReadOnly(context.Context, string) (bool, string, error) {
	f.calls++
	if f.readOnly {
		return true, "", nil
	}
	return false, "reason", nil
}

// The readonly check runs in the checker (owner T14), never in the Chemotion runtime the snippets
// run in: a snippet there could reset the check.
func TestReadOnlyAndClose(t *testing.T) {
	checker := &fakeChecker{}
	e, rt, ana := newFake(t, Options{Checker: checker})
	rt.readOnly = true // the Chemotion runtime would say yes: it must not be asked
	if ok, reason, err := e.ReadOnly(context.Background(), "x"); ok || reason != "reason" || err != nil {
		t.Error(ok, reason, err)
	}
	checker.readOnly = true
	if ok, _, _ := e.ReadOnly(context.Background(), "x"); !ok {
		t.Error("not read-only")
	}
	if checker.calls != 2 {
		t.Errorf("checker asked %d times", checker.calls)
	}
	if len(rt.requests) != 0 {
		t.Error("the check started the Chemotion kernel")
	}
	e.Execute(context.Background(), "p", "x", "chemotion", "") // starts the Chemotion kernel
	if err := e.Close(context.Background()); err != nil || !rt.closed || !ana.closed {
		t.Errorf("close: %v %v %v", err, rt.closed, ana.closed)
	}
	// Closed: the next request starts a kernel again; closing twice is fine.
	if err := e.CloseChemotion(context.Background()); err != nil {
		t.Error(err)
	}
	e.newRuntime = func(context.Context, config.Config) (runtime, string, error) {
		return nil, "", errors.New(NoReleaseText)
	}
	if got := e.Execute(context.Background(), "p", "x", "chemotion", ""); !strings.Contains(got, NoReleaseText) {
		t.Error(got)
	}
}

func TestRuntimeStartFailsWithoutRelease(t *testing.T) {
	e, _, _ := newFake(t, Options{Workspace: t.TempDir()})
	e.newRuntime = e.startRuntime
	if _, _, err := e.chemotion(context.Background()); err == nil || err.Error() != NoReleaseText {
		t.Fatalf("got %v", err)
	}
}

func TestLoadConfigIsUsedPerRun(t *testing.T) {
	calls := 0
	e, _, _ := newFake(t, Options{LoadConfig: func() (config.Config, error) {
		calls++
		if calls == 2 {
			return config.Config{}, errors.New("Set the Chemotion URL in the settings.")
		}
		return config.Config{URL: "http://x", ExecutionTimeout: 10, JupyterURL: "http://j"}, nil
	}})
	e.Execute(context.Background(), "p", "x", "chemotion", "")
	if got := e.Execute(context.Background(), "p", "x", "chemotion", ""); !strings.Contains(got, "Set the Chemotion URL") {
		t.Error(got)
	}
}

var _ agent.Executor = (*Executor)(nil)

// --- the adapter ------------------------------------------------------------------------

type fakeClient struct {
	opts    []jupyter.ExecuteOptions
	out     *jupyter.Outcome
	closed  []string
	killed  []string
	restart int
}

func (f *fakeClient) Execute(_ context.Context, _, _ string, opt jupyter.ExecuteOptions) (*jupyter.Outcome, error) {
	f.opts = append(f.opts, opt)
	return f.out, nil
}
func (f *fakeClient) Interrupt(context.Context, string) error { return nil }
func (f *fakeClient) Restart(context.Context, string) error   { f.restart++; return nil }
func (f *fakeClient) Shutdown(_ context.Context, id string) error {
	f.killed = append(f.killed, id)
	return nil
}
func (f *fakeClient) CloseSession(_ context.Context, path string) error {
	f.closed = append(f.closed, path)
	return nil
}

func TestAdapterMapsExecuteAndExpressions(t *testing.T) {
	c := &fakeClient{out: &jupyter.Outcome{OK: true, Stdout: "s", UserExpressions: map[string]jupyter.UserExpression{
		"r": {Status: "ok", Data: map[string]json.RawMessage{"application/json": json.RawMessage(`{"a":1}`)}},
		"e": {Status: "error", EName: "NameError", EValue: "x"}}}}
	a := &kernelAdapter{client: c, id: "k1", notebook: "F/jobs/chemotion.ipynb"}
	rep, err := a.Execute(context.Background(), "code", kernel.ExecOptions{Silent: true, UserExpressions: map[string]string{"r": "_r"}})
	if err != nil || !rep.OK() || rep.Text != "s" {
		t.Fatal(rep, err)
	}
	if string(rep.UserExpressions["r"].Data["application/json"]) != `{"a":1}` || rep.UserExpressions["e"].ErrName != "NameError" {
		t.Errorf("expressions %+v", rep.UserExpressions)
	}
	o := c.opts[0]
	if o.Timeout != 0 || !o.Silent || !o.NoHistory || o.Grace <= 0 || o.UserExpressions["r"] != "_r" {
		t.Errorf("options %+v (no timeout: the Runtime owns it)", o)
	}
	c.out = &jupyter.Outcome{OK: false, Error: "Traceback...", ErrName: "ZeroDivisionError", ErrValue: "division by zero"}
	rep, _ = a.Execute(context.Background(), "1/0", kernel.ExecOptions{StoreHistory: true})
	if rep.OK() || rep.Error == nil || rep.Error.Name != "ZeroDivisionError" || rep.Error.Traceback != "Traceback..." || c.opts[1].NoHistory {
		t.Errorf("failure %+v %+v", rep, c.opts[1])
	}
	_ = a.Restart(context.Background())
	_ = a.Shutdown(context.Background())
	if c.restart != 1 || !reflect.DeepEqual(c.closed, []string{"F/jobs/chemotion.ipynb"}) || !reflect.DeepEqual(c.killed, []string{"k1"}) {
		t.Errorf("restart %d closed %v killed %v", c.restart, c.closed, c.killed)
	}
}

func TestStartDirectoryDecodesTheHex(t *testing.T) {
	dir := "/home/me/Jupyter Notes/ünï/F/conv"
	text := "'" + hex.EncodeToString([]byte(dir)) + "'"
	raw, _ := json.Marshal(text)
	c := &fakeClient{out: &jupyter.Outcome{OK: true, UserExpressions: map[string]jupyter.UserExpression{
		"d": {Status: "ok", Data: map[string]json.RawMessage{"text/plain": raw}}}}}
	a := &kernelAdapter{client: c, id: "k"}
	got, err := a.startDirectory(context.Background())
	if err != nil || got != dir {
		t.Fatalf("got %q %v", got, err)
	}
	c.out = &jupyter.Outcome{OK: true}
	if _, err := a.startDirectory(context.Background()); !errors.Is(err, errNoDirectory) {
		t.Errorf("got %v", err)
	}
}

// --- the jobs registry ---------------------------------------------------------------------

func TestNoOsExecInTheNonTestFiles(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, _ := os.ReadFile(f)
		if strings.Contains(string(data), `"os/exec"`) {
			t.Errorf("%s imports os/exec: Go never starts Python", f)
		}
	}
}

// G15: the release folder the notebook's setup cell puts on sys.path (kernel.Runtime.ReleaseDir).
func TestReleaseDir(t *testing.T) {
	if got := (&Executor{opts: Options{Tag: "v402.0.1"}}).ReleaseDir(); got != "~/.chemassistent/chemotionapi/v402.0.1" {
		t.Errorf("default root: %q", got)
	}
	if got := (&Executor{opts: Options{Tag: "v402.0.1", Root: "/srv/api/"}}).ReleaseDir(); got != "/srv/api/v402.0.1" {
		t.Errorf("own root: %q", got)
	}
	if got := (&Executor{opts: Options{Workspace: t.TempDir()}}).ReleaseDir(); got != "" {
		t.Errorf("no release: %q", got)
	}
	// A running kernel keeps the release it started with, even when another one was chosen since.
	started := &Executor{opts: Options{Tag: "v402.0.2"}}
	started.startedTag.Store("v402.0.1")
	if got := started.ReleaseDir(); got != "~/.chemassistent/chemotionapi/v402.0.1" {
		t.Errorf("started kernel: %q", got)
	}
}

// G15 review: the setup cell gets the ELN the snippets ran against.
func TestELNOfTheLastRun(t *testing.T) {
	e := &Executor{}
	if _, _, ok := e.ELN(); ok {
		t.Error("no run yet")
	}
	e.eln.Store(elnTarget{URL: "http://new-eln", VerifyTLS: false})
	if url, verify, ok := e.ELN(); !ok || url != "http://new-eln" || verify {
		t.Errorf("%q %v %v", url, verify, ok)
	}
}
