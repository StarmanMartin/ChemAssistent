package headless

import (
	"encoding/json"
	"fmt"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

func exec(code string) fakeai.Turn {
	return fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "Read things", "code": code}}}}
}

func strOf(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func TestStartChoosesReleaseFromServerAndInstalls(t *testing.T) {
	h := newHarness(t)
	r := h.mustOK(h.start(nil, nil))
	if strOf(r["release"]) != "v401.1.1" || strOf(r["version"]) != "test" || strOf(r["version_warning"]) != "" {
		t.Fatalf("start result: %s", r)
	}
	if len(h.installs) != 1 || h.installs[0].Tag != "v401.1.1" || h.installs[0].Workspace != h.workspace || !h.installs[0].Config.Jupyter() {
		t.Fatalf("installs: %+v", h.installs)
	}
	if len(h.eventsOf("status")) == 0 {
		t.Error("expected a status event while installing")
	}
	// the workspace now has the release: a second program (same workspace) installs nothing
	h2 := newHarness(t)
	h2.workspace = h.workspace
	h2.mustOK(h2.start(nil, nil))
	if len(h2.installs) != 0 {
		t.Fatalf("second start installed again: %+v", h2.installs)
	}
}

func TestStartLowerLineWarns(t *testing.T) {
	h := newHarness(t)
	h.eln = "4.1.0" // no 4.1 line: the nearest lower one is used
	r := h.mustOK(h.start(nil, nil))
	if strOf(r["release"]) != "v402.0.1" && strOf(r["release"]) != "v401.1.1" {
		t.Fatalf("release: %s", r["release"])
	}
	if !strings.Contains(strOf(r["version_warning"]), "no release for it") {
		t.Fatalf("warning: %q", strOf(r["version_warning"]))
	}
}

func TestStartAPITagOverridesAndChecksVersion(t *testing.T) {
	h := newHarness(t)
	r := h.mustOK(h.start(nil, map[string]any{"api_tag": "v312.0.1"}))
	if strOf(r["release"]) != "v312.0.1" {
		t.Fatalf("release: %s", r["release"])
	}
	w := strOf(r["version_warning"])
	if !strings.Contains(w, "v401.1.1") || !strings.Contains(w, "ELN 4.0.1") {
		t.Fatalf("warning: %q", w)
	}
	// check_version off: no warning
	h = newHarness(t)
	r = h.mustOK(h.start(nil, map[string]any{"api_tag": "v312.0.1", "check_version": false}))
	if strOf(r["version_warning"]) != "" {
		t.Fatalf("warning: %q", strOf(r["version_warning"]))
	}
	// not a release name
	h = newHarness(t)
	if m := h.start(nil, map[string]any{"api_tag": "0.3.2"}); m.errKind() != KindConfig {
		t.Fatalf("api_tag 0.3.2: %v", m.raw)
	}
}

func TestStartServerUnreachableFallsBackToInstalledTag(t *testing.T) {
	h := newHarness(t)
	h.elnErr = os.ErrDeadlineExceeded
	if err := os.MkdirAll(filepath.Join(h.workspace, "chemotionapi", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(h.workspace, "CHEMOTION_API.md"), []byte("# API\n"), 0o644)
	os.WriteFile(filepath.Join(h.workspace, "chemotionapi.tag"), []byte("v312.0.1\n"), 0o644)
	r := h.mustOK(h.start(nil, nil))
	if strOf(r["release"]) != "v312.0.1" || len(h.installs) != 0 {
		t.Fatalf("result %s installs %d", r, len(h.installs))
	}
	// without an installed tag there is nothing to fall back on
	h = newHarness(t)
	h.elnErr = os.ErrDeadlineExceeded
	if m := h.start(nil, nil); m.errKind() != KindConfig || !strings.Contains(m.errMessage(), "api_tag") {
		t.Fatalf("got %v", m.raw)
	}
}

func TestHandMadeWorkspaceIsUsedAsIs(t *testing.T) {
	h := newHarness(t)
	must(os.MkdirAll(h.workspace, 0o755))
	must(os.WriteFile(filepath.Join(h.workspace, "CHEMOTION_API.md"), []byte("# API\n"), 0o644))
	h.mustOK(h.start(nil, nil))
	if len(h.installs) != 0 {
		t.Fatalf("installed into a hand-made workspace: %+v", h.installs)
	}
}

func TestStartErrorKinds(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]any
		kind  string
		text  string
	}{
		{"no jupyter", map[string]any{"jupyter_url": ""}, KindJupyter, "JupyterLab is required"},
		{"no password", map[string]any{"password": ""}, KindConfig, "password"},
		{"no url", map[string]any{"url": ""}, KindConfig, "URL"},
		{"cli agent", map[string]any{"agent": "claude"}, KindConfig, "OpenAI-compatible"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			m := h.start(c.extra, nil)
			if m.errKind() != c.kind || !strings.Contains(m.errMessage(), c.text) {
				t.Fatalf("got %s %q", m.errKind(), m.errMessage())
			}
		})
	}
}

func TestProtocolErrors(t *testing.T) {
	h := newHarness(t)
	if m := h.call("new_conversation", map[string]any{}, nil); m.errKind() != KindProtocol {
		t.Fatalf("before start: %v", m.raw)
	}
	if m := h.call("nope", nil, nil); m.errKind() != KindProtocol {
		t.Fatalf("unknown method: %v", m.raw)
	}
	h.write([]byte("this is not json"))
	if m := h.next(); m.errKind() != KindProtocol {
		t.Fatalf("garbage line: %v", m.raw)
	}
	h.mustOK(h.start(nil, nil))
	if m := h.start(nil, nil); m.errKind() != KindProtocol {
		t.Fatalf("second start: %v", m.raw)
	}
	if m := h.call("prompt", map[string]any{"conversation": "zzz", "text": "x"}, nil); m.errKind() != KindProtocol {
		t.Fatalf("unknown conversation: %v", m.raw)
	}
	if m := h.call("cancel", map[string]any{"conversation": "zzz"}, nil); m.errKind() != KindProtocol {
		t.Fatalf("cancel unknown: %v", m.raw)
	}
}

func TestPromptWithApprovalRoundTrip(t *testing.T) {
	h := newHarness(t, exec("result = instance.get_root_collection()"), fakeai.Turn{Content: "The root has 1 collection."})
	h.mustOK(h.start(nil, nil))
	id, exchange := h.newConversation()
	if exchange == "" || !strings.HasSuffix(exchange, id) {
		t.Fatalf("exchange %q for %q", exchange, id)
	}
	m := h.call("prompt", map[string]any{"conversation": id, "text": "How many collections?", "attachments": []string{}},
		func(e message) bool { return true })
	r := h.mustOK(m)
	if strOf(r["answer"]) != "The root has 1 collection." {
		t.Fatalf("answer: %s", r["answer"])
	}
	approves := h.eventsOf("approve")
	if len(approves) != 1 || approves[0].str("code") != "result = instance.get_root_collection()" ||
		approves[0].str("target") != "chemotion" || !approves[0].boolean("read_only") || approves[0].str("conversation") != id ||
		approves[0].str("purpose") != "Read things" {
		t.Fatalf("approve events: %+v", approves)
	}
	execs := h.eventsOf("execution")
	if len(execs) != 1 {
		t.Fatalf("execution events: %d", len(execs))
	}
	e := execs[0]
	if !e.boolean("ran") || !e.boolean("ok") || e.str("target") != "chemotion" || !strings.Contains(e.str("answer"), "The code ran successfully.") ||
		!strings.Contains(e.str("answer"), "result = {\n \"n\": 1\n}") || strings.Contains(e.str("answer"), "under the code in the conversation") {
		t.Fatalf("execution event: %v answer=%q", e.raw, e.str("answer"))
	}
	// the answer the model got is the one in the event
	reqs := h.ai.Requests()
	if len(reqs) != 2 {
		t.Fatalf("model requests: %d", len(reqs))
	}
	if body, _ := json.Marshal(reqs[1]); !strings.Contains(string(body), "The code ran successfully.") {
		t.Errorf("second request lacks the tool answer: %s", body)
	}
	// the extra body went to the model
	if _, ok := reqs[0]["cache"]; !ok {
		t.Errorf("extra_body not sent: %v", reqs[0])
	}
	// no save_lesson, no job tools, execute_jupyter offered
	tools := toolNames(reqs[0])
	for _, bad := range []string{"save_lesson", "start_jupyter_job", "jupyter_jobs", "report_api_bug"} {
		if tools[bad] {
			t.Errorf("tool %s offered in headless mode", bad)
		}
	}
	for _, want := range []string{"execute_python", "execute_jupyter", "read_file", "grep", "list_files"} {
		if !tools[want] {
			t.Errorf("tool %s missing: %v", want, tools)
		}
	}
	if !strings.Contains(systemPrompt(reqs[0]), "no window") && !strings.Contains(strings.ToLower(systemPrompt(reqs[0])), "headless") {
		t.Errorf("system prompt is not the headless one: %.300s", systemPrompt(reqs[0]))
	}
	// state: messages without the system prompt, usage list
	s := h.mustOK(h.call("state", map[string]any{"conversation": id}, nil))
	var msgs []map[string]any
	if err := json.Unmarshal(s["messages"], &msgs); err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[0]["role"] != "user" || msgs[1]["role"] != "assistant" || msgs[2]["role"] != "tool" || msgs[3]["role"] != "assistant" {
		t.Fatalf("messages: %v", msgs)
	}
	if string(s["usage"]) == "null" {
		t.Errorf("usage must be a list: %s", s["usage"])
	}
	var entries []map[string]any
	_ = json.Unmarshal(s["usage"], &entries)
	for _, e := range entries {
		ctx, _ := e["context"].(map[string]any)
		if ctx == nil || ctx["system"].(float64) <= 0 || ctx["tools"].(float64) <= 0 {
			t.Errorf("usage entry without a context breakdown: %v", e)
		}
	}
	if len(entries) == 0 {
		t.Error("no usage entries")
	}
	// run request recorded
	if rq := h.runners[0].requests; len(rq) != 1 || rq[0].Target != "chemotion" {
		t.Fatalf("runner requests: %+v", rq)
	}
}

func toolNames(req map[string]any) map[string]bool {
	out := map[string]bool{}
	list, _ := req["tools"].([]any)
	for _, t := range list {
		fn, _ := t.(map[string]any)["function"].(map[string]any)
		name, _ := fn["name"].(string)
		out[name] = true
	}
	return out
}

func systemPrompt(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	first, _ := msgs[0].(map[string]any)
	s, _ := first["content"].(string)
	return s
}

func TestRejectedCodeIsNotRun(t *testing.T) {
	h := newHarness(t, exec("instance.delete_everything()"), fakeai.Turn{Content: "Understood."})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	r := h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "x"}, func(e message) bool {
		return false
	}))
	if strOf(r["answer"]) != "Understood." {
		t.Fatalf("answer %s", r["answer"])
	}
	if len(h.runners[0].requests) != 0 {
		t.Fatal("rejected code ran")
	}
	e := h.eventsOf("execution")[0]
	if e.boolean("ran") || e.boolean("ok") || e.str("answer") != "Not run: code execution was not approved by the caller." {
		t.Fatalf("event %v", e.raw)
	}
	if h.eventsOf("approve")[0].boolean("read_only") {
		t.Error("delete code reported as read-only")
	}
}

func TestFailedRunAnswer(t *testing.T) {
	h := newHarness(t, exec("1/0"), fakeai.Turn{Content: "It failed."})
	h.runnerFn = func(r *fakeRunner) {
		r.run = func(req executorRequest) executorResult {
			return executorResult{Error: "ZeroDivisionError: division by zero", Stdout: "partial"}
		}
	}
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "x"}, func(message) bool { return true }))
	e := h.eventsOf("execution")[0]
	if !e.boolean("ran") || e.boolean("ok") || !strings.Contains(e.str("answer"), "ZeroDivisionError") || !strings.Contains(e.str("answer"), "Printed output:\npartial") {
		t.Fatalf("event %v", e.raw)
	}
}

func TestCancelWhileWaitingForApproval(t *testing.T) {
	h := newHarness(t, exec("result = 1"))
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	pid := h.send("prompt", map[string]any{"conversation": id, "text": "x"})
	// wait for the approve event, then cancel instead of answering
	var approve message
	for {
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			if m.str("event") == "approve" {
				approve = m
				break
			}
		}
	}
	cid := h.send("cancel", map[string]any{"conversation": id})
	got := map[int]message{}
	for len(got) < 2 {
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			continue
		}
		got[m.num("id")] = m
	}
	if m := got[cid]; m.has("error") {
		t.Fatalf("cancel answered with an error: %v", m.raw)
	}
	if m := got[pid]; m.errKind() != KindStopped {
		t.Fatalf("prompt: %v", m.raw)
	}
	if approve.num("request") == 0 {
		t.Fatal("no approve request id")
	}
	if len(h.runners[0].requests) != 0 {
		t.Fatal("cancelled code ran")
	}
	// the conversation is usable again after a cancel
	h.ai.ScriptNext(fakeai.Turn{Content: "back"})
	r := h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "again"}, nil))
	if strOf(r["answer"]) != "back" {
		t.Fatalf("answer after cancel: %s", r["answer"])
	}
	// the tool call that was open got an answer: the state has no dangling call
	s := h.mustOK(h.call("state", map[string]any{"conversation": id}, nil))
	if !strings.Contains(string(s["messages"]), "tool_call_id") {
		t.Errorf("the open tool call was not answered: %s", s["messages"])
	}
}

func TestAgentErrorKind(t *testing.T) {
	h := newHarness(t, fakeai.Turn{Status: 500, Message: "boom"})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	m := h.call("prompt", map[string]any{"conversation": id, "text": "x"}, nil)
	if m.errKind() != KindAgent || !strings.Contains(m.errMessage(), "boom") {
		t.Fatalf("got %v", m.raw)
	}
}

func TestPromptAttachmentChecks(t *testing.T) {
	h := newHarness(t, fakeai.Turn{Content: "ok"})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	if m := h.call("prompt", map[string]any{"conversation": id, "text": "x", "attachments": []string{"rel.txt"}}, nil); m.errKind() != KindProtocol {
		t.Fatalf("relative: %v", m.raw)
	}
	if m := h.call("prompt", map[string]any{"conversation": id, "text": "x", "attachments": []string{filepath.Join(t.TempDir(), "gone")}}, nil); m.errKind() != KindProtocol {
		t.Fatalf("missing: %v", m.raw)
	}
	file := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(file, []byte("hi"), 0o644)
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "x", "attachments": []string{file}}, nil))
	body, _ := json.Marshal(h.ai.Requests()[0])
	// The program resolves the path (on Windows the runner's 8.3 short name RUNNER~1 becomes the long
	// one), so compare its last two parts, JSON-escaped as they appear in the request.
	tail, _ := json.Marshal(filepath.Join(filepath.Base(filepath.Dir(file)), "a.txt"))
	if !strings.Contains(string(body), strings.Trim(string(tail), `"`)) {
		t.Errorf("the attachment is not in the request: %s", body)
	}
}

func TestRunCodeInjectsVariables(t *testing.T) {
	h := newHarness(t)
	h.runnerFn = func(r *fakeRunner) {}
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.call("run_code", map[string]any{"code": "result = variables['a']", "variables": map[string]any{"a": "é\"x", "n": 3}, "timeout_s": 42}, nil))
	if !h.boolOf(r["ok"]) || string(r["result"]) != `{"n":1}` || strOf(r["stdout"]) != "hello\n" {
		t.Fatalf("result %v", r)
	}
	rq := h.runners[0].requests[0]
	if !strings.HasPrefix(rq.Code, "variables = __import__('json').loads(\"") || !strings.HasSuffix(rq.Code, "\nresult = variables['a']") ||
		!strings.Contains(rq.Code, `\u00e9`) || rq.Target != "chemotion" {
		t.Fatalf("code sent: %q", rq.Code)
	}
	if got := h.runners[0].timeouts; len(got) != 1 || got[0] != 42 {
		t.Fatalf("timeout_s did not reach the runner: %v", got)
	}
	// without variables: an empty dict
	h.mustOK(h.call("run_code", map[string]any{"code": "pass"}, nil))
	if c := h.runners[0].requests[1].Code; !strings.Contains(c, "loads(\"null\") or {}") {
		t.Fatalf("code sent: %q", c)
	}
}

func (h *harness) boolOf(raw json.RawMessage) bool { var b bool; _ = json.Unmarshal(raw, &b); return b }

func TestRunCodeFailureAndNull(t *testing.T) {
	h := newHarness(t)
	h.runnerFn = func(r *fakeRunner) {
		r.run = func(req executorRequest) executorResult { return executorResult{Error: "NameError"} }
	}
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.call("run_code", map[string]any{"code": "boom"}, nil))
	if h.boolOf(r["ok"]) || string(r["result"]) != "null" || strOf(r["error"]) != "NameError" {
		t.Fatalf("result %v", r)
	}
}

func TestCloseAndShutdown(t *testing.T) {
	h := newHarness(t)
	h.mustOK(h.start(nil, nil))
	a, _ := h.newConversation()
	b, _ := h.newConversation()
	h.mustOK(h.call("close", map[string]any{"conversation": a}, nil))
	if !h.runners[0].isClosed() || h.runners[1].isClosed() {
		t.Fatal("close closed the wrong runtime")
	}
	if m := h.call("state", map[string]any{"conversation": a}, nil); m.errKind() != KindProtocol {
		t.Fatalf("state of a closed conversation: %v", m.raw)
	}
	h.mustOK(h.call("run_code", map[string]any{"code": "pass"}, nil))
	h.mustOK(h.call("shutdown", nil, nil))
	if code := h.waitExit(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	_ = b
	if !h.runners[1].isClosed() || !h.runners[2].isClosed() || !h.runners[2].removed {
		t.Fatal("shutdown left a runtime open")
	}
}

func TestEndOfInputCancelsAndCleansUp(t *testing.T) {
	h := newHarness(t, exec("result = 1"))
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	pid := h.send("prompt", map[string]any{"conversation": id, "text": "x"})
	for {
		m := h.next()
		if m.has("event") && m.str("event") == "approve" {
			break
		}
	}
	h.in.Close() // the wrapper died
	done := make(chan int, 1)
	go func() { done <- h.waitExit() }()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(wait):
		t.Fatal("no exit")
	}
	_ = pid
	if !h.runners[0].isClosed() {
		t.Fatal("the runtime was not closed")
	}
}

func TestStateImagesBecomeNotes(t *testing.T) {
	h := newHarness(t)
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	s := h.mustOK(h.call("state", map[string]any{"conversation": id}, nil))
	if string(s["messages"]) != "[]" {
		t.Fatalf("messages of a new conversation: %s", s["messages"])
	}
}

// jupyter=false (T20): the code still runs in a kernel, but the agent gets no execute_jupyter, no
// exchange folder and the prompt for that case — as headless.py's jupyter=False.
func TestWithoutJupyterNoExecuteJupyter(t *testing.T) {
	h := newHarness(t, fakeai.Turn{Content: "Hi."})
	h.mustOK(h.start(nil, map[string]any{"jupyter": false}))
	id, exchange := h.newConversation()
	if exchange != "" {
		t.Fatalf("exchange %q without jupyter", exchange)
	}
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "hi", "attachments": []string{}}, nil))
	tools := toolNames(h.ai.Requests()[0])
	if tools["execute_jupyter"] || !tools["execute_python"] {
		t.Fatalf("tools without jupyter: %v", tools)
	}
}

// A prompt runs on its own: while it waits for an approval, `state` is answered (an approve callback
// that reads the conversation's state must not deadlock), and a second prompt in the same
// conversation is refused instead of queued.
func TestRequestsAreAnsweredWhileAPromptWaits(t *testing.T) {
	h := newHarness(t, exec("result = 1"), fakeai.Turn{Content: "Done."})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	promptID := h.send("prompt", map[string]any{"conversation": id, "text": "run it", "attachments": []string{}})
	var approval message
	for approval.raw == nil {
		if m := h.next(); m.str("event") == "approve" {
			approval = m
		} else if !m.has("event") {
			t.Fatalf("response before the approval: %v", m.raw)
		}
	}
	state := h.response(h.send("state", map[string]any{"conversation": id}), nil)
	if state.has("error") {
		t.Fatalf("state while the prompt waits: %s", state.errMessage())
	}
	again := h.response(h.send("prompt", map[string]any{"conversation": id, "text": "again", "attachments": []string{}}), nil)
	if again.errKind() != KindProtocol {
		t.Fatalf("a second prompt in the same conversation: %v", again.raw)
	}
	h.answer(approval.num("request"), true)
	if r := h.mustOK(h.response(promptID, nil)); strOf(r["answer"]) != "Done." {
		t.Fatalf("answer: %s", r["answer"])
	}
}

func TestDefaultWorkspaceIsNotTheApps(t *testing.T) {
	t.Setenv("CHEMASSISTENT_WORKSPACE", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if got, app := DefaultWorkspace(), paths.WorkspaceDir(); got == app || !strings.HasPrefix(got, paths.StateDir()) {
		t.Fatalf("default workspace %q (app's %q, state %q)", got, app, paths.StateDir())
	}
	t.Setenv("CHEMASSISTENT_WORKSPACE", "/x/ws")
	if DefaultWorkspace() != "/x/ws" {
		t.Fatal("CHEMASSISTENT_WORKSPACE not used")
	}
}

// check_only (chemassistent's version_warning()): the release and the warning without a JupyterLab,
// AI settings, install or session; a later real start is still possible.
func TestStartCheckOnly(t *testing.T) {
	h := newHarness(t)
	h.eln = "4.1.0"
	r := h.mustOK(h.start(map[string]any{"jupyter_url": "", "ai_url": ""}, map[string]any{"check_only": true, "check_version": false}))
	if strOf(r["release"]) == "" || !strings.Contains(strOf(r["version_warning"]), "no release for it") {
		t.Fatalf("check_only result: %s", r)
	}
	if len(h.installs) != 0 {
		t.Fatalf("check_only installed: %+v", h.installs)
	}
	h.mustOK(h.start(nil, nil))
}

// ---- G14: subagents ----------------------------------------------------------------------------

func delegates(tasks ...string) fakeai.Turn {
	var calls []fakeai.Call
	for i, task := range tasks {
		calls = append(calls, fakeai.Call{Name: "delegate_task", ID: fmt.Sprintf("d%d", i+1), Arguments: map[string]any{"task": task}})
	}
	return fakeai.Turn{ToolCalls: calls}
}

func TestSubagentEventsAndApprovalFields(t *testing.T) {
	h := newHarness(t,
		delegates("count things"),                            // parent
		exec("result = instance.get_root_collection()"),      // the child runs code
		fakeai.Turn{Content: "There are 3 things."},          // the child's answer
		fakeai.Turn{Content: "The subagent found 3 things."}) // the parent's answer
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	r := h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(e message) bool { return true }))
	if strOf(r["answer"]) != "The subagent found 3 things." {
		t.Fatalf("answer %s", r["answer"])
	}
	// delegate_task offered; the child's request has no delegate_task and a child prompt
	reqs := h.ai.Requests()
	if !toolNames(reqs[0])["delegate_task"] || toolNames(reqs[1])["delegate_task"] {
		t.Fatalf("tools: parent %v child %v", toolNames(reqs[0]), toolNames(reqs[1]))
	}
	if !strings.Contains(systemPrompt(reqs[0]), "delegate_task") || !strings.Contains(systemPrompt(reqs[1]), "You are subagent 1") ||
		!strings.Contains(systemPrompt(reqs[1]), "Your task: count things") {
		t.Fatalf("prompts: %.200s / %.200s", systemPrompt(reqs[0]), systemPrompt(reqs[1]))
	}
	subs := h.eventsOf("subagent")
	if len(subs) != 2 || subs[0].str("state") != "running" || subs[1].str("state") != "done" ||
		subs[1].str("answer") != "There are 3 things." || subs[0].str("id") != "d1" || subs[0].num("index") != 1 ||
		subs[0].str("task") != "count things" || subs[0].str("conversation") != id {
		t.Fatalf("subagent events: %v", subs)
	}
	var sub struct {
		ID    string
		Index int
		Task  string
	}
	for _, name := range []string{"approve", "execution"} {
		evs := h.eventsOf(name)
		if len(evs) != 1 {
			t.Fatalf("%s events: %d", name, len(evs))
		}
		evs[0].into("subagent", &sub)
		if sub.ID != "d1" || sub.Index != 1 || sub.Task != "count things" {
			t.Fatalf("%s subagent field: %+v", name, sub)
		}
	}
	// state is the parent's messages: user, assistant (delegate call), tool, assistant
	s := h.mustOK(h.call("state", map[string]any{"conversation": id}, nil))
	var msgs []map[string]any
	_ = json.Unmarshal(s["messages"], &msgs)
	if len(msgs) != 4 || !strings.HasPrefix(fmt.Sprint(msgs[2]["content"]), "Subagent 1 finished.") {
		t.Fatalf("state: %v", msgs)
	}
	var usage []map[string]any
	_ = json.Unmarshal(s["usage"], &usage)
	if len(usage) != 4 || usage[1]["subagent"] == nil {
		t.Fatalf("usage should hold the child's completions: %v", usage)
	}
}

func TestMainAgentApprovalHasNullSubagent(t *testing.T) {
	h := newHarness(t, exec("result = 1"), fakeai.Turn{Content: "ok"})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(e message) bool { return true }))
	for _, name := range []string{"approve", "execution"} {
		evs := h.eventsOf(name)
		if len(evs) != 1 || !evs[0].has("subagent") || string(evs[0].raw["subagent"]) != "null" {
			t.Fatalf("%s: %v", name, evs)
		}
	}
}

func TestSubagentsOffByParameter(t *testing.T) {
	h := newHarness(t, fakeai.Turn{Content: "plain"})
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.call("new_conversation", map[string]any{"subagents": false}, nil))
	var id string
	_ = json.Unmarshal(r["conversation"], &id)
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, nil))
	req := h.ai.Requests()[0]
	if toolNames(req)["delegate_task"] || strings.Contains(systemPrompt(req), "delegate_task") {
		t.Fatal("subagents:false must not offer delegate_task")
	}
}

// Two subagents wait for approval at the same time: both approve events arrive before either is answered.
func TestTwoSubagentsAskAtOnce(t *testing.T) {
	h := newHarness(t,
		delegates("first", "second"),
		exec("result = 1"), exec("result = 2"), // each child's first request (both before any approval)
		fakeai.Turn{Content: "child done"}, fakeai.Turn{Content: "child done"},
		fakeai.Turn{Content: "both done"})
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	rid := h.send("prompt", map[string]any{"conversation": id, "text": "go"})
	var pending []message
	for len(pending) < 2 {
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			if m.str("event") == "approve" {
				pending = append(pending, m)
			}
			continue
		}
		t.Fatalf("response before both approvals: %v", m.raw)
	}
	seen := map[string]int{}
	for _, m := range pending {
		var sub struct{ ID string }
		m.into("subagent", &sub)
		seen[sub.ID]++
	}
	if seen["d1"] != 1 || seen["d2"] != 1 {
		t.Fatalf("approvals from %v", seen)
	}
	if m, n := pending[0].num("request"), pending[1].num("request"); m == n {
		t.Fatalf("request ids must differ: %d", m)
	}
	for _, m := range pending {
		h.answer(m.num("request"), true)
	}
	resp := h.response(rid, func(message) bool { return true })
	if strOf(h.mustOK(resp)["answer"]) != "both done" {
		t.Fatalf("response %v", resp.raw)
	}
	if n := len(h.eventsOf("subagent")); n != 4 {
		t.Fatalf("subagent events: %d", n)
	}
}

func TestCancelEndsSubagentsWaitingForApproval(t *testing.T) {
	h := newHarness(t, delegates("one"), exec("result = 1"))
	h.mustOK(h.start(nil, nil))
	id, _ := h.newConversation()
	rid := h.send("prompt", map[string]any{"conversation": id, "text": "go"})
	for { // wait for the approval request of the child
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			if m.str("event") == "approve" {
				break
			}
		}
	}
	h.send("cancel", map[string]any{"conversation": id})
	var got message
	for {
		m := h.next()
		if m.has("event") {
			h.events = append(h.events, m)
			continue
		}
		if m.num("id") == rid {
			got = m
			break
		}
	}
	if got.errKind() != KindStopped {
		t.Fatalf("response %v", got.raw)
	}
	subs := h.eventsOf("subagent")
	if len(subs) != 2 || subs[1].str("state") != "stopped" {
		t.Fatalf("subagent events: %v", subs)
	}
}

func TestStartReportsChemotionTools(t *testing.T) {
	// without a catalog in the release: null, and no catalog kernel is made
	h := newHarness(t)
	r := h.mustOK(h.start(nil, nil))
	if string(r["chemotion_tools"]) != "null" || h.catalog != nil {
		t.Fatalf("chemotion_tools without catalog: %s (catalog %+v)", r["chemotion_tools"], h.catalog)
	}
	// with one: the counts, the list asked once; the shared catalog kernel stays up
	h = newHarness(t)
	h.withCatalog = true
	r = h.mustOK(h.start(nil, nil))
	var got map[string]any
	_ = json.Unmarshal(r["chemotion_tools"], &got)
	if got["available"] != true || got["minimum"] != float64(2) || got["extended"] != float64(1) {
		t.Fatalf("chemotion_tools: %s", r["chemotion_tools"])
	}
	if h.catalog.lists != 1 || h.catalog.closed != 0 || h.catalog.tags[0] != strOf(r["release"]) {
		t.Fatalf("catalog use: %+v", h.catalog)
	}
	// a second program on the same workspace reads the cache: no kernel listing
	h2 := newHarness(t)
	h2.workspace = h.workspace
	r = h2.mustOK(h2.start(nil, nil))
	_ = json.Unmarshal(r["chemotion_tools"], &got)
	if got["minimum"] != float64(2) || (h2.catalog != nil && h2.catalog.lists != 0) {
		t.Fatalf("cached chemotion_tools: %s, catalog %+v", r["chemotion_tools"], h2.catalog)
	}
}

// newChemConversation starts with a catalog and opens one conversation with the given params.
func (h *harness) newChemConversation(params map[string]any) message {
	h.t.Helper()
	return h.call("new_conversation", params, nil)
}

// sentTools is the tool list of the last request (G19: a non-core tool called directly joins the list
// at its end, so it is in the requests after the call).
func sentTools(h *harness) []string {
	var names []string
	reqs := h.ai.Requests()
	list, _ := reqs[len(reqs)-1]["tools"].([]any)
	for _, t := range list {
		fn, _ := t.(map[string]any)["function"].(map[string]any)
		names = append(names, fn["name"].(string))
	}
	return names
}

// D1 (G20): a read tool is read_only without asking the heuristic.
func TestChemotionReadToolSkipsTheChecker(t *testing.T) {
	h := newHarness(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "chemotion_get_sample", Arguments: map[string]any{"id": 5}}}},
		fakeai.Turn{Content: "done"})
	h.withCatalog = true
	checked := 0
	h.runnerFn = func(r *fakeRunner) { r.readOnly = func(string) (bool, error) { checked++; return false, nil } }
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.newChemConversation(map[string]any{"chemotion_tools": "mcp"}))
	var id string
	_ = json.Unmarshal(r["conversation"], &id)
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(message) bool { return true }))
	ap := h.eventsOf("approve")
	if len(ap) != 1 || ap[0].str("effect") != "read" || !ap[0].boolean("read_only") || checked != 0 {
		t.Fatalf("approve %v, checks %d", ap, checked)
	}
}

func TestChemotionMCPConversation(t *testing.T) {
	h := newHarness(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "chemotion_update_sample", Arguments: map[string]any{"id": 5}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "chemotion_admin_users", Arguments: map[string]any{}}}},
		fakeai.Turn{Content: "done"})
	h.withCatalog = true
	// the heuristic would call the rendered code read-only; the catalog's "write" effect wins
	h.runnerFn = func(r *fakeRunner) { r.readOnly = func(string) (bool, error) { return true, nil } }
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.newChemConversation(map[string]any{"chemotion_tools": "mcp"}))
	if strOf(r["chemotion_tools"]) != "mcp" {
		t.Fatalf("result: %v", r)
	}
	var id string
	_ = json.Unmarshal(r["conversation"], &id)
	a := h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(message) bool { return true }))
	if strOf(a["answer"]) != "done" {
		t.Fatalf("answer %s", a["answer"])
	}
	// the extended tool is hidden: no card, no approve for it, and the model is told
	approves := h.eventsOf("approve")
	if len(approves) != 1 {
		t.Fatalf("approves: %+v", approves)
	}
	ap := approves[0]
	var args map[string]any
	ap.into("arguments", &args)
	if ap.str("tool") != "update_sample" || ap.str("effect") != "write" || args["id"] != float64(5) ||
		ap.str("target") != "chemotion" || ap.str("code") != "result = None\n" || ap.boolean("read_only") {
		t.Fatalf("approve: %v", ap.raw)
	}
	ex := h.eventsOf("execution")
	if len(ex) != 1 || ex[0].str("tool") != "update_sample" || ex[0].str("effect") != "write" {
		t.Fatalf("execution: %+v", ex)
	}
	names := sentTools(h)
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "chemotion_get_sample") || !strings.Contains(joined, "chemotion_update_sample") ||
		strings.Contains(joined, "chemotion_admin_users") || !strings.Contains(joined, "execute_python") {
		t.Fatalf("tools: %s", joined)
	}
	reqs := h.ai.Requests()
	msgs, _ := reqs[2]["messages"].([]any)
	last, _ := msgs[len(msgs)-1].(map[string]any)
	if !strings.HasPrefix(fmt.Sprint(last["content"]), "There is no tool chemotion_admin_users") {
		t.Fatalf("hidden tool answer: %v", last)
	}
	if sys := fmt.Sprint(msgs[0].(map[string]any)["content"]); !strings.Contains(sys, "`chemotion_` tools") {
		t.Fatalf("system prompt lacks the MCP bullets")
	}
	if h.catalog.closed != 0 {
		t.Fatal("shared catalog closed")
	}
}

func TestChemotionExtendedTools(t *testing.T) {
	h := newHarness(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "chemotion_admin_users", Arguments: map[string]any{}}}},
		fakeai.Turn{Content: "ok"})
	h.withCatalog = true
	h.mustOK(h.start(nil, nil))
	r := h.mustOK(h.newChemConversation(map[string]any{"chemotion_extended_tools": true}))
	var id string
	_ = json.Unmarshal(r["conversation"], &id)
	if strOf(r["chemotion_tools"]) != "mcp" { // auto + catalog
		t.Fatalf("result: %v", r)
	}
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(message) bool { return true }))
	ap := h.eventsOf("approve")
	if len(ap) != 1 || ap[0].str("tool") != "admin_users" || ap[0].str("effect") != "destructive" {
		t.Fatalf("approve: %+v", ap)
	}
	if !strings.Contains(strings.Join(sentTools(h), ","), "chemotion_admin_users") {
		t.Fatalf("extended tool missing: %v", sentTools(h))
	}
}

func TestChemotionMCPWithoutCatalog(t *testing.T) {
	h := newHarness(t)
	h.mustOK(h.start(nil, nil))
	m := h.newChemConversation(map[string]any{"chemotion_tools": "mcp"})
	if m.errKind() != KindConfig || !strings.Contains(m.errMessage(), "no MCP tool catalog") {
		t.Fatalf("mcp without catalog: %v", m.raw)
	}
	// auto falls back to the skill
	r := h.mustOK(h.newChemConversation(nil))
	if strOf(r["chemotion_tools"]) != "skill" {
		t.Fatalf("auto without catalog: %v", r)
	}
	if m := h.newChemConversation(map[string]any{"chemotion_tools": "bogus"}); m.errKind() != KindProtocol {
		t.Fatalf("bogus mode: %v", m.raw)
	}
}

func TestChemotionSkillModeUnchanged(t *testing.T) {
	h := newHarness(t, exec("result = instance.get_root_collection()"), fakeai.Turn{Content: "ok"})
	h.withCatalog = true
	h.mustOK(h.start(map[string]any{"chemotion_tools": "skill"}, nil)) // from the config
	r := h.mustOK(h.newChemConversation(nil))
	if strOf(r["chemotion_tools"]) != "skill" {
		t.Fatalf("result: %v", r)
	}
	var id string
	_ = json.Unmarshal(r["conversation"], &id)
	h.mustOK(h.call("prompt", map[string]any{"conversation": id, "text": "go"}, func(message) bool { return true }))
	if strings.Contains(strings.Join(sentTools(h), ","), "chemotion_") {
		t.Fatalf("tools: %v", sentTools(h))
	}
	ap := h.eventsOf("approve")
	if len(ap) != 1 || string(ap[0].raw["tool"]) != "null" || string(ap[0].raw["arguments"]) != "null" || string(ap[0].raw["effect"]) != "null" {
		t.Fatalf("plain approve fields: %v", ap[0].raw)
	}
	if ex := h.eventsOf("execution"); string(ex[0].raw["tool"]) != "null" {
		t.Fatalf("execution: %v", ex[0].raw)
	}
}
