package ipc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type fake struct {
	mu      sync.Mutex
	shows   int
	hotkeys int
	execs   chan [5]string
	release chan string
	gone    chan struct{}
}

func newFake() *fake {
	return &fake{execs: make(chan [5]string, 4), release: make(chan string), gone: make(chan struct{}, 1)}
}
func (f *fake) Show()   { f.mu.Lock(); f.shows++; f.mu.Unlock() }
func (f *fake) Hotkey() { f.mu.Lock(); f.hotkeys++; f.mu.Unlock() }
func (f *fake) count() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shows, f.hotkeys
}
func (f *fake) Execute(ctx context.Context, session, purpose, code, target, tool string) string {
	f.execs <- [5]string{session, purpose, code, target, tool}
	select {
	case text := <-f.release:
		return text
	case <-ctx.Done():
		f.gone <- struct{}{}
		return ""
	}
}
func (f *fake) MCP(ctx context.Context, session, kind string) any {
	return map[string]any{"kind": kind, "session": session, "tools": []string{"a"}}
}

// tempDir is short: AF_UNIX paths are limited to ~100 bytes. Nothing here uses
// paths.SocketPath(), so the real socket of an installed app is never touched.
func tempDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "ipc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func wait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

func configs(t *testing.T) map[string]Config {
	dir := tempDir(t)
	return map[string]Config{
		"unix": {Socket: filepath.Join(dir, "s.sock")},
		"tcp":  {TCP: true, EndpointFile: filepath.Join(dir, "sub", "endpoint.json")},
	}
}

func TestShowHotkeyExecute(t *testing.T) {
	for name, cfg := range configs(t) {
		t.Run(name, func(t *testing.T) {
			h := newFake()
			srv := NewServer(cfg, h)
			if err := srv.Listen(); err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			if !cfg.TCP {
				if info, _ := os.Stat(cfg.Socket); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
					t.Errorf("socket mode %v", info.Mode())
				}
				if srv.Token() != "" {
					t.Error("unix socket has a token")
				}
			} else {
				if srv.Token() == "" || !strings.HasPrefix(srv.Address(), "127.0.0.1:") {
					t.Errorf("tcp endpoint %q %q", srv.Address(), srv.Token())
				}
				if info, _ := os.Stat(cfg.EndpointFile); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
					t.Errorf("endpoint mode %v", info.Mode())
				}
			}
			if err := cfg.Send(TypeShow); err != nil {
				t.Fatal(err)
			}
			if err := cfg.Send(TypeHotkey); err != nil {
				t.Fatal(err)
			}
			wait(t, "show+hotkey", func() bool { s, k := h.count(); return s == 1 && k == 1 })

			done := make(chan string, 1)
			go func() {
				raw, err := cfg.Call(context.Background(), Request{Type: TypeExecute, Session: "s1", Purpose: "p", Code: strings.Repeat("x", 300_000)})
				if err != nil {
					done <- "ERR " + err.Error()
					return
				}
				var out struct{ Text string }
				json.Unmarshal(raw, &out)
				done <- out.Text
			}()
			got := <-h.execs
			if got[0] != "s1" || got[1] != "p" || len(got[2]) != 300_000 || got[3] != "chemotion" || got[4] != "" {
				t.Errorf("execute args %v", got[:2])
			}
			select { // no 5 s timeout: it simply waits
			case text := <-done:
				t.Fatalf("answered too early: %q", text)
			case <-time.After(300 * time.Millisecond):
			}
			h.release <- "ran ä"
			if text := <-done; text != "ran ä" {
				t.Errorf("text %q", text)
			}

			raw, err := cfg.Call(context.Background(), Request{Type: TypeMCPTools, Session: "s2"})
			if err != nil || !strings.Contains(string(raw), `"kind":"mcp_tools"`) {
				t.Errorf("mcp %s %v", raw, err)
			}
			srv.Close()
			if err := cfg.Send(TypeShow); err == nil {
				t.Error("send after close succeeded")
			}
			if _, err := os.Stat(cfg.Socket); cfg.Socket != "" && !cfg.TCP && err == nil {
				t.Error("socket not removed")
			}
		})
	}
}

func TestExecuteCancelledByClient(t *testing.T) {
	cfg := configs(t)["unix"]
	h := newFake()
	srv := NewServer(cfg, h)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := cfg.Call(ctx, Request{Type: TypeExecute, Code: "1"}); errc <- err }()
	<-h.execs
	cancel()
	if err := <-errc; err == nil {
		t.Error("cancelled call returned no error")
	}
	select {
	case <-h.gone:
	case <-time.After(2 * time.Second):
		t.Fatal("handler was not told the client is gone")
	}
}

func TestWrongTokenAndGarbageDropped(t *testing.T) {
	cfg := configs(t)["tcp"]
	h := newFake()
	srv := NewServer(cfg, h)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	send := func(line string) {
		conn, err := net.Dial("tcp", srv.Address())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.Write([]byte(line))
		conn.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 10)
		if n, _ := conn.Read(buf); n != 0 {
			t.Errorf("answered %q", buf[:n])
		}
	}
	send(`{"type":"show","token":"wrong"}` + "\n")
	send(`{"type":"show"}` + "\n")
	send("not json\n")
	send("[1]\n")
	send(`{"type":"execute","token":"wrong","code":"1"}` + "\n")
	if s, k := h.count(); s != 0 || k != 0 || len(h.execs) != 0 {
		t.Errorf("dropped requests were handled: %d %d", s, k)
	}
	send(`{"type":"show","token":"` + srv.Token() + `"}` + "\n")
	wait(t, "right token", func() bool { s, _ := h.count(); return s == 1 })
	// a request over MaxRequestBytes without a newline is dropped
	conn, _ := net.Dial("tcp", srv.Address())
	conn.Write([]byte(`{"type":"show","token":"` + srv.Token() + `","code":"` + strings.Repeat("a", MaxRequestBytes)))
	conn.Close()
	time.Sleep(100 * time.Millisecond)
	if s, _ := h.count(); s != 1 {
		t.Errorf("oversized request handled: %d", s)
	}
}

func TestEndpointFileRemovedOnlyWithOwnToken(t *testing.T) {
	cfg := configs(t)["tcp"]
	srv := NewServer(cfg, newFake())
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	// another instance took over the endpoint file
	other := NewServer(cfg, newFake())
	if err := other.Listen(); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if _, err := os.Stat(cfg.EndpointFile); err != nil {
		t.Error("the new instance's endpoint file was removed")
	}
	other.Close()
	if _, err := os.Stat(cfg.EndpointFile); err == nil {
		t.Error("endpoint file left")
	}
}

func TestStaleSocketReplaced(t *testing.T) {
	cfg := configs(t)["unix"]
	os.WriteFile(cfg.Socket, []byte("stale"), 0o600)
	srv := NewServer(cfg, newFake())
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	srv.Close()
}

func TestNoRunningApp(t *testing.T) {
	cfg := Config{TCP: true, EndpointFile: filepath.Join(tempDir(t), "none.json")}
	if err := cfg.Send(TypeShow); err == nil {
		t.Error("expected an error")
	}
	if _, err := cfg.Call(context.Background(), Request{Type: TypeExecute}); err == nil {
		t.Error("expected an error")
	}
	unix := Config{Socket: filepath.Join(tempDir(t), "gone.sock")}
	if err := unix.Send(TypeShow); err == nil {
		t.Error("expected an error")
	}
}
