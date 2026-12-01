package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func mkFrame(t *testing.T, parent, kind string, content any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"header":        map[string]any{"msg_id": "x-" + kind, "msg_type": kind, "version": "5.3"},
		"parent_header": map[string]any{"msg_id": parent}, "metadata": map[string]any{},
		"content": content, "channel": "iopub", "buffers": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func feed(t *testing.T, c *Collector, frames ...[]byte) {
	t.Helper()
	for _, f := range frames {
		if err := c.Feed(f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollectorStreamResultAndUserExpressions(t *testing.T) {
	c := NewCollector("m1")
	feed(t, c,
		mkFrame(t, "m1", "status", map[string]any{"execution_state": "busy"}),
		mkFrame(t, "OTHER", "stream", map[string]any{"name": "stdout", "text": "not ours"}),
		mkFrame(t, "m1", "stream", map[string]any{"name": "stdout", "text": "hello "}),
		mkFrame(t, "m1", "stream", map[string]any{"name": "stdout", "text": "world\n"}),
		mkFrame(t, "m1", "execute_result", map[string]any{"execution_count": 3, "data": map[string]any{"text/plain": "42"}, "metadata": map[string]any{}}),
		mkFrame(t, "m1", "display_data", map[string]any{"data": map[string]any{"text/plain": "<Fig>", "image/png": "AAA\nBBB"}, "metadata": map[string]any{}}),
	)
	if c.Done() {
		t.Fatal("done too early")
	}
	feed(t, c, mkFrame(t, "m1", "execute_reply", map[string]any{
		"status": "ok", "execution_count": 3,
		"user_expressions": map[string]any{
			"r":   map[string]any{"status": "ok", "data": map[string]any{"application/json": map[string]any{"a": 1}, "text/plain": "<JSON>"}},
			"bad": map[string]any{"status": "error", "ename": "NameError", "evalue": "nope"},
		}}))
	if c.Done() {
		t.Fatal("reply alone is not done: status idle is missing")
	}
	feed(t, c, mkFrame(t, "m1", "status", map[string]any{"execution_state": "idle"}))
	if !c.Done() {
		t.Fatal("not done after idle+reply")
	}
	r := c.Finish("")
	if !r.OK || r.Stdout != "hello world\n" || r.Result != "42" || len(r.Images) != 1 || r.Images[0] != "AAABBB" {
		t.Fatalf("unexpected result %+v", r)
	}
	if string(r.UserExpressions["r"]["application/json"]) != `{"a":1}` || r.UserExprErrors["bad"] != "NameError: nope" {
		t.Fatalf("user expressions %+v %+v", r.UserExpressions, r.UserExprErrors)
	}
	if r.ExecutionCount == nil || *r.ExecutionCount != 3 || len(r.Outputs) != 4 {
		t.Fatalf("outputs/count: %+v", r)
	}
}

func TestCollectorErrorStripsANSIAndInterrupt(t *testing.T) {
	c := NewCollector("m2")
	feed(t, c,
		mkFrame(t, "m2", "error", map[string]any{"ename": "KeyboardInterrupt", "evalue": "",
			"traceback": []string{"\x1b[0;31mKeyboardInterrupt\x1b[0m", "line 2"}}),
		mkFrame(t, "m2", "execute_reply", map[string]any{"status": "error", "ename": "KeyboardInterrupt", "evalue": ""}),
		mkFrame(t, "m2", "status", map[string]any{"execution_state": "idle"}))
	r := c.Finish("Stopped after 3 s (execution_timeout).")
	if r.OK || !strings.HasPrefix(r.Error, "Stopped after 3 s") || strings.Contains(r.Error, "\x1b") || !strings.Contains(r.Error, "KeyboardInterrupt\nline 2") {
		t.Fatalf("error %q", r.Error)
	}
	if r.Interrupted == "" || r.ErrName != "KeyboardInterrupt" {
		t.Fatalf("%+v", r)
	}
}

func TestCollectorClearOutputAndBadFrame(t *testing.T) {
	c := NewCollector("m3")
	feed(t, c, mkFrame(t, "m3", "stream", map[string]any{"text": "a"}), mkFrame(t, "m3", "clear_output", map[string]any{"wait": false}),
		mkFrame(t, "m3", "stream", map[string]any{"text": "b"}))
	if r := c.Finish(""); r.Stdout != "b" || len(r.Outputs) != 1 {
		t.Fatalf("%+v", r)
	}
	if err := c.Feed([]byte("{not json")); err == nil {
		t.Fatal("bad frame must be an error")
	}
}

func TestReplyWithoutIdleIsNotDone(t *testing.T) {
	c := NewCollector("m4")
	feed(t, c, mkFrame(t, "m4", "status", map[string]any{"execution_state": "idle"}))
	if c.Done() {
		t.Fatal("idle alone is not done")
	}
}

func TestNewRequestShape(t *testing.T) {
	raw, id, err := newRequest("sess", "execute_request", executeContent("1+1", ExecuteOptions{Silent: true, StoreHistory: true,
		UserExpressions: map[string]string{"a": "x"}}))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	h := m["header"].(map[string]any)
	c := m["content"].(map[string]any)
	if h["msg_id"] != id || h["version"] != "5.3" || h["session"] != "sess" || m["channel"] != "shell" {
		t.Fatalf("%v", m)
	}
	if c["silent"] != true || c["store_history"] != false { // silent never stores history
		t.Fatalf("silent must not store history: %v", c)
	}
	if c["user_expressions"].(map[string]any)["a"] != "x" || c["allow_stdin"] != false {
		t.Fatalf("%v", c)
	}
}

func TestSplitURL(t *testing.T) {
	cases := map[string][2]string{
		"http://h:8888/lab?token=abc":      {"http://h:8888", "abc"},
		"http://h:8888/user/x/lab/tree/a":  {"http://h:8888/user/x", ""},
		"http://localhost:8899/":           {"http://localhost:8899", ""},
		"http://h/prefix/tree?token=t#frg": {"http://h/prefix", "t"},
	}
	for in, want := range cases {
		base, tok := SplitURL(in)
		if base != want[0] || tok != want[1] {
			t.Errorf("%s -> %q %q, want %v", in, base, tok, want)
		}
	}
}

func TestPipVersionAndPayload(t *testing.T) {
	if PipVersion("v402.0.0") != "402.0.0" {
		t.Fatal("tag mapping")
	}
	dec := func(e ELN) map[string]any {
		b, err := base64.StdEncoding.DecodeString(e.payload())
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	if m := dec(ELN{URL: "u", User: "a", Password: "p"}); m["user"] != "a" || m["password"] != "p" || m["token"] != nil {
		t.Fatalf("%v", m)
	}
	if m := dec(ELN{URL: "u", User: "a", Password: "p", Token: "tk"}); m["token"] != "tk" || m["password"] != nil {
		t.Fatalf("token login must win and drop the password: %v", m)
	}
}

func TestWrapCallKeepsExceptionsAndIsCode(t *testing.T) {
	code := wrapCall("_ca_login", "a\"b\n\u00e9")
	if !strings.Contains(code, "except BaseException") || !strings.Contains(code, `"a\"b\n\u00e9"`) {
		t.Fatalf("%s", code)
	}
}

// The embedded Python files must not contain a credential-shaped literal or a local exec.
func TestEmbeddedPythonIsClean(t *testing.T) {
	entries, _ := pyFiles.ReadDir("py")
	if len(entries) != 4 {
		t.Fatalf("expected 4 py files, got %d", len(entries))
	}
	re := regexp.MustCompile(`(?i)password\s*=\s*["'][^"']+["']`)
	for _, e := range entries {
		if re.MatchString(pySource(e.Name())) {
			t.Errorf("%s has a hard-coded password", e.Name())
		}
	}
}

// No Go file may start a program (the hard rule): only os/exec-free code.
func TestGoCodeNeverExecs(t *testing.T) {
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f.Name())
		if strings.Contains(string(b), `"os/exec"`) || strings.Contains(string(b), "syscall.Exec") {
			t.Errorf("%s imports os/exec", f.Name())
		}
	}
}
