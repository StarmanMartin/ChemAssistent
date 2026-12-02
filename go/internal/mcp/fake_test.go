package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
)

// The scripted MCP server of the tests (tests/fake_mcp.py): a raw JSON-RPC
// server, not the SDK's, so the client is tried against an independent
// implementation. Run as a program it speaks MCP on stdio: the test binary
// itself, started with FAKE_MCP_SERVER=1 (see TestMain) and the flags
// --fail-start / --ignore-stdin; fakeHTTP is the same server over Streamable
// HTTP (JSON answers, or SSE).
//
// Tools: echo (read-only, returns its text and structured content), fail (a
// tool error), slow (sleeps; for cancelling), stamp (returns $FAKE_MCP_MARK,
// to see the environment arrive), pid (the server's process id) and spawn
// (starts a child sleeper in the server's process group, answers its pid).

const fakeEnv = "FAKE_MCP_SERVER"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeEnv) {
	case "":
		os.Exit(m.Run())
	case "sleeper":
		time.Sleep(10 * time.Minute)
	default:
		fakeStdio(os.Args[1:])
	}
}

type obj = map[string]any

var fakeTools = []obj{
	{"name": "echo", "description": "Echo a text back.", "annotations": obj{"readOnlyHint": true},
		"inputSchema": obj{"type": "object", "properties": obj{"text": obj{"type": "string"}}, "required": []string{"text"}}},
	{"name": "fail", "description": "Always fails.", "inputSchema": obj{"type": "object", "properties": obj{}}},
	{"name": "slow", "description": "Sleeps.", "inputSchema": obj{"type": "object", "properties": obj{}}},
	{"name": "stamp", "description": "Returns $FAKE_MCP_MARK.", "inputSchema": obj{"type": "object"}},
	{"name": "pid", "description": "The server's process id.", "inputSchema": obj{"type": "object"}},
	{"name": "spawn", "description": "Starts a sleeping child.", "inputSchema": obj{"type": "object"}},
}

// fakeAnswer is the response to one JSON-RPC message (nil for notifications).
func fakeAnswer(message obj) obj {
	method, id := message["method"], message["id"]
	if id == nil {
		return nil
	}
	params, _ := message["params"].(obj)
	reply := func(result any) obj { return obj{"jsonrpc": "2.0", "id": id, "result": result} }
	fail := func(code int, text string) obj {
		return obj{"jsonrpc": "2.0", "id": id, "error": obj{"code": code, "message": text}}
	}
	switch method {
	case "initialize":
		return reply(obj{"protocolVersion": params["protocolVersion"], "capabilities": obj{"tools": obj{}},
			"serverInfo": obj{"name": "fake-mcp", "version": "1.0"}})
	case "tools/list":
		// Two pages, to test the cursor.
		if params["cursor"] == nil || params["cursor"] == "" {
			return reply(obj{"tools": fakeTools[:2], "nextCursor": "page2"})
		}
		return reply(obj{"tools": fakeTools[2:]})
	case "tools/call":
		args, _ := params["arguments"].(obj)
		text := func(s string) obj { return obj{"type": "text", "text": s} }
		switch params["name"] {
		case "echo":
			return reply(obj{"content": []obj{text(fmt.Sprintf("echo: %v", args["text"]))}, "structuredContent": obj{"text": args["text"]}})
		case "fail":
			return reply(obj{"content": []obj{text("it broke")}, "isError": true})
		case "slow":
			time.Sleep(30 * time.Second)
			return reply(obj{"content": []obj{}})
		case "stamp":
			return reply(obj{"content": []obj{text(os.Getenv("FAKE_MCP_MARK"))}})
		case "pid":
			return reply(obj{"content": []obj{text(fmt.Sprint(os.Getpid()))}})
		case "spawn":
			return reply(obj{"content": []obj{text(fmt.Sprint(spawnSleeper()))}})
		}
		return fail(-32602, fmt.Sprintf("no tool %v", params["name"]))
	case "ping":
		return reply(obj{})
	}
	return fail(-32601, "unknown")
}

func fakeStdio(args []string) {
	flags := strings.Join(args, " ")
	if strings.Contains(flags, "--fail-start") {
		fmt.Fprintln(os.Stderr, "fake-mcp: missing API key")
		os.Exit(3)
	}
	fmt.Fprintln(os.Stderr, "fake-mcp starting")
	var lock sync.Mutex
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			var message obj
			if json.Unmarshal(line, &message) == nil {
				// "slow" must not block the others (cancelling, closing).
				go func() {
					if reply := fakeAnswer(message); reply != nil {
						data, _ := json.Marshal(reply)
						lock.Lock()
						fmt.Fprintf(os.Stdout, "%s\n", data)
						lock.Unlock()
					}
				}()
			}
		}
		if err != nil {
			break
		}
	}
	if strings.Contains(flags, "--ignore-stdin") {
		time.Sleep(10 * time.Minute) // a server that does not end when its input does
	}
	os.Exit(0)
}

// fakeHTTP is the server over Streamable HTTP.
type fakeHTTP struct {
	*httptest.Server
	sse bool

	mu       sync.Mutex
	requests []fakeRequest
	deleted  string
}

type fakeRequest struct {
	message obj
	header  http.Header
}

func newFakeHTTP(t *testing.T, sse bool) *fakeHTTP {
	f := &fakeHTTP{sse: sse}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

func (f *fakeHTTP) URL() string { return f.Server.URL + "/mcp" }

func (f *fakeHTTP) last() fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func (f *fakeHTTP) sessionDeleted() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleted
}

func (f *fakeHTTP) serve(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		f.mu.Lock()
		f.deleted = r.Header.Get("Mcp-Session-Id")
		f.mu.Unlock()
		w.WriteHeader(200)
		return
	case http.MethodPost:
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var message obj
	_ = json.NewDecoder(r.Body).Decode(&message)
	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{message, r.Header.Clone()})
	f.mu.Unlock()
	reply := fakeAnswer(message)
	if reply == nil {
		w.WriteHeader(202)
		return
	}
	body, _ := json.Marshal(reply)
	if message["method"] == "initialize" {
		w.Header().Set("Mcp-Session-Id", "session-1")
	}
	if f.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		// A notification first: it must be skipped.
		fmt.Fprint(w, "data: {\"jsonrpc\": \"2.0\", \"method\": \"notifications/message\", \"params\": {\"level\": \"info\", \"data\": \"x\"}}\n\n")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(body)
}

// ---- helpers of the tests -------------------------------------------------

// private redirects the config and state folders to throwaway directories
// (never the user's) and puts an empty in-memory keyring behind keystore.
func private(t *testing.T) *keystoretest.Fake {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	for _, name := range []string{config.PasswordEnv, config.AITokenEnv, config.GeminiTokenEnv} {
		t.Setenv(name, "")
	}
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	return keystoretest.Install(t)
}

// stdioSpec is the fake server as a configured program (the test binary itself).
func stdioSpec(t *testing.T, name string, args []string, env ...string) config.MCPServer {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := config.NewMap()
	m.Set("name", name)
	m.Set("command", exe)
	list := make([]any, len(args))
	for i, a := range args {
		list[i] = a
	}
	m.Set("args", list)
	e := config.NewMap()
	e.Set(fakeEnv, "1")
	for i := 0; i+1 < len(env); i += 2 {
		e.Set(env[i], env[i+1])
	}
	m.Set("env", e)
	return config.NormalizeMCPServer(m)
}

func httpSpec(name, url string, headers ...string) config.MCPServer {
	h := config.NewMap()
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return config.NormalizeMCPServer(config.MapOf("name", name, "url", url, "headers", h))
}
