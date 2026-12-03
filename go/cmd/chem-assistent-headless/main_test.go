package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

// binary builds the program without cgo into a temp dir.
func binary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "chem-assistent-headless")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-X main.Version=9.9.9", "-o", out, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, msg)
	}
	return out
}

func TestVersion(t *testing.T) {
	out, err := exec.Command(binary(t), "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "9.9.9" {
		t.Fatalf("--version printed %q", out)
	}
}

// proc is the program under test.
type proc struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     io.WriteCloser
	lines  chan map[string]json.RawMessage
	stderr *strings.Builder
	nextID int
	events []map[string]json.RawMessage
}

func start(t *testing.T, env ...string) *proc {
	t.Helper()
	p := &proc{t: t, lines: make(chan map[string]json.RawMessage, 1000), stderr: &strings.Builder{}}
	p.cmd = exec.Command(binary(t))
	p.cmd.Env = append(os.Environ(), env...)
	p.cmd.Stderr = p.stderr
	in, err := p.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.in = in
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("stdout carries a line that is no JSON object: %q", sc.Text())
				continue
			}
			p.lines <- m
		}
		close(p.lines)
	}()
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() })
	return p
}

func (p *proc) str(m map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(m[key], &s)
	return s
}

// call sends a request and returns its response; approvals are answered by approve (nil: yes).
func (p *proc) call(method string, params any, approve func(map[string]json.RawMessage) bool) map[string]json.RawMessage {
	p.t.Helper()
	p.nextID++
	raw, _ := json.Marshal(map[string]any{"id": p.nextID, "method": method, "params": params})
	if _, err := p.in.Write(append(raw, '\n')); err != nil {
		p.t.Fatal(err)
	}
	timeout := time.After(15 * time.Minute)
	for {
		select {
		case m, ok := <-p.lines:
			if !ok {
				p.t.Fatalf("the program ended; stderr:\n%s", p.stderr)
			}
			if _, isEvent := m["event"]; isEvent {
				p.events = append(p.events, m)
				if p.str(m, "event") == "approve" {
					var req int
					_ = json.Unmarshal(m["request"], &req)
					ok := approve == nil || approve(m)
					a, _ := json.Marshal(map[string]any{"method": "approve", "params": map[string]any{"request": req, "ok": ok}})
					_, _ = p.in.Write(append(a, '\n'))
				}
				continue
			}
			var id int
			_ = json.Unmarshal(m["id"], &id)
			if id == p.nextID {
				return m
			}
		case <-timeout:
			p.t.Fatalf("timeout; stderr:\n%s", p.stderr)
		}
	}
}

func (p *proc) ok(m map[string]json.RawMessage) map[string]json.RawMessage {
	p.t.Helper()
	if e, bad := m["error"]; bad {
		p.t.Fatalf("error response %s; stderr:\n%s", e, p.stderr)
	}
	var r map[string]json.RawMessage
	_ = json.Unmarshal(m["result"], &r)
	return r
}

func TestBinaryProtocolRoundTrip(t *testing.T) {
	ai := fakeai.New(fakeai.Turn{Content: "Hello from the model."})
	defer ai.Close()
	p := start(t, "XDG_STATE_HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "APPDATA="+t.TempDir(), "LOCALAPPDATA="+t.TempDir())
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "CHEMOTION_API.md"), []byte("# API\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := p.ok(p.call("start", map[string]any{
		"config": map[string]any{"url": "http://eln.test", "user": "u", "password": "p", "ai_url": ai.URL(), "ai_token": "t", "ai_model": "fake",
			"jupyter_url": "http://127.0.0.1:1", "jupyter_token": "x"},
		"api_tag": "v401.1.1", "check_version": false, "workspace": workspace, "exchange_dir": t.TempDir(), "jupyter": true}, nil))
	if p.str(r, "version") != "9.9.9" || p.str(r, "release") != "v401.1.1" {
		t.Fatalf("start: %v", r)
	}
	c := p.ok(p.call("new_conversation", map[string]any{}, nil))
	id := p.str(c, "conversation")
	if id == "" || !strings.Contains(p.str(c, "notebook_url"), id) {
		t.Fatalf("new_conversation: %v", c)
	}
	a := p.ok(p.call("prompt", map[string]any{"conversation": id, "text": "hi"}, nil))
	if p.str(a, "answer") != "Hello from the model." {
		t.Fatalf("answer: %v", a)
	}
	s := p.ok(p.call("state", map[string]any{"conversation": id}, nil))
	if !strings.Contains(string(s["messages"]), "Hello from the model.") {
		t.Fatalf("state: %v", s)
	}
	p.ok(p.call("shutdown", nil, nil))
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("exit: %v\n%s", err, p.stderr)
	}
}

func TestBinaryExitsOnClosedInput(t *testing.T) {
	p := start(t)
	_ = p.in.Close()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the program did not end after its input closed")
	}
}
