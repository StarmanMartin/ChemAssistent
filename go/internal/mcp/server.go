package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
)

// Timeouts of mcp_client.py.
const (
	// StartTimeout: npx/uvx/docker download a server on its first start.
	StartTimeout = 120 * time.Second
	ListTimeout  = 60 * time.Second
	// closeGrace is how long a stdio server may take to end after its stdin is
	// closed before its whole process group is killed.
	closeGrace = 2500 * time.Millisecond
)

// ClientInfo is what the client calls itself.
var ClientInfo = &sdk.Implementation{Name: "ChemAssistent", Version: "1"}

// Tool is one tool of a server as it announced it.
type Tool struct {
	Name        string
	Title       string
	Description string
	// InputSchema is the JSON schema as the server sent it (nil: none).
	InputSchema any
	// ReadOnly is the tool's readOnlyHint.
	ReadOnly bool
}

// Server is one MCP server (McpServer): Start connects, initializes and lists
// the tools, Call runs one, Close ends it.
type Server struct {
	Spec config.MCPServer
	Name string
	// Info is "<server name> <version>" after Start.
	Info  string
	Tools []Tool

	mu      sync.Mutex
	session *sdk.ClientSession
	cmd     *exec.Cmd // stdio
	stderr  *tail
	pid     int
	reaped  bool
	trace   *httpTrace // http
}

// NewServer is a server that is not started.
func NewServer(spec config.MCPServer) *Server {
	return &Server{Spec: spec, Name: spec.Name}
}

// Running reports whether Start succeeded and Close was not called.
func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session != nil
}

func (s *Server) newClient() *sdk.Client {
	// No capabilities: the server's roots/sampling requests are refused.
	return sdk.NewClient(ClientInfo, &sdk.ClientOptions{Capabilities: &sdk.ClientCapabilities{}})
}

// Start connects, initializes and lists the tools; the error is an *Error
// ("Cancelled by the user." when ctx is cancelled). A server that fails to start
// is ended again.
func (s *Server) Start(ctx context.Context, timeout time.Duration) error {
	var transport sdk.Transport
	if s.Spec.URL != "" {
		transport = s.httpTransport()
	} else {
		t, err := s.stdioTransport()
		if err != nil {
			return err
		}
		transport = t
	}
	initCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(initCtx, s.killNow) // a silent server must not outlive the wait
	cs, err := s.newClient().Connect(initCtx, transport, &sdk.ClientSessionOptions{ProtocolVersion: ProtocolVersion})
	stop()
	if err != nil {
		s.killNow()
		return s.explain("initialize", err, ctx, initCtx, timeout, true)
	}
	s.mu.Lock()
	s.session = cs
	s.mu.Unlock()
	if res := cs.InitializeResult(); res != nil && res.ServerInfo != nil {
		s.Info = strings.TrimSpace(res.ServerInfo.Name + " " + res.ServerInfo.Version)
	}
	tools, err := s.listTools(ctx, cs)
	if err != nil {
		s.Close()
		return err
	}
	s.Tools = tools
	return nil
}

func (s *Server) listTools(ctx context.Context, cs *sdk.ClientSession) ([]Tool, error) {
	var tools []Tool
	cursor := ""
	for range MaxToolPages {
		pageCtx, cancel := context.WithTimeout(ctx, ListTimeout)
		page, err := cs.ListTools(pageCtx, &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			err = s.explain("tools/list", err, ctx, pageCtx, ListTimeout, false)
			cancel()
			return nil, err
		}
		cancel()
		for _, t := range page.Tools {
			if t == nil || t.Name == "" {
				continue
			}
			tool := Tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema}
			if t.Annotations != nil {
				tool.ReadOnly = t.Annotations.ReadOnlyHint
			}
			tools = append(tools, tool)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	return tools, nil
}

// CallResult is a tools/call answer (result_parts).
type CallResult struct {
	// OK is false when the tool reported an error (isError).
	OK bool
	// Text is the text of the content parts, joined by blank lines (images,
	// audio and resource links as a short note).
	Text string
	// Structured is the structuredContent (nil: none).
	Structured any
}

// Call runs one tool; arguments is anything that marshals to a JSON object
// (a json.RawMessage keeps the key order). The error is an *Error: "Cancelled
// by the user." when ctx is cancelled, a timeout, or the server's problem.
func (s *Server) Call(ctx context.Context, tool string, arguments any, timeout time.Duration) (CallResult, error) {
	s.mu.Lock()
	cs := s.session
	s.mu.Unlock()
	if cs == nil {
		return CallResult{}, errorf(s.Name + " is not running.")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	s.traceReset()
	res, err := cs.CallTool(callCtx, &sdk.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		return CallResult{}, s.explain("tools/call", err, ctx, callCtx, timeout, false)
	}
	return resultParts(res), nil
}

func resultParts(res *sdk.CallToolResult) CallResult {
	var parts []string
	for _, item := range res.Content {
		switch c := item.(type) {
		case *sdk.TextContent:
			parts = append(parts, c.Text)
		case *sdk.ImageContent:
			parts = append(parts, fmt.Sprintf("[image (%s, %d bytes), not shown]", orUnknown(c.MIMEType), len(c.Data)))
		case *sdk.AudioContent:
			parts = append(parts, fmt.Sprintf("[audio (%s, %d bytes), not shown]", orUnknown(c.MIMEType), len(c.Data)))
		case *sdk.EmbeddedResource:
			if c.Resource == nil {
				parts = append(parts, "[resource ]")
			} else if c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else {
				parts = append(parts, "[resource "+c.Resource.URI+"]")
			}
		case *sdk.ResourceLink:
			parts = append(parts, "[resource "+c.URI+": "+c.Name+"]")
		}
	}
	return CallResult{OK: !res.IsError, Text: strings.Join(parts, "\n\n"), Structured: res.StructuredContent}
}

func orUnknown(mime string) string {
	if mime == "" {
		return "unknown type"
	}
	return mime
}

// Close ends the server: the session (stdio: stdin closed, the spec's way;
// the process group killed when it does not end; http: the session deleted).
func (s *Server) Close() {
	s.mu.Lock()
	cs := s.session
	s.session = nil
	stdio := s.Spec.URL == ""
	s.mu.Unlock()
	if cs == nil {
		return
	}
	done := make(chan struct{})
	go func() { _ = cs.Close(); close(done) }()
	if stdio {
		select {
		case <-done:
		case <-time.After(closeGrace):
			s.killNow() // npx and the node it started
			<-done
		}
		if runtime.GOOS != "windows" {
			// The program ended, but what it started may still run in its group (the node of npx,
			// the python of uvx); harmless when the group is empty.
			s.killNow()
		}
		return
	}
	<-done
}

// explain is the text of a failed request, an *Error (the Python's McpError
// texts): cancelled, timed out, the server ended (with its stderr), the HTTP
// failure, or the server's error.
func (s *Server) explain(method string, err error, parent, callCtx context.Context, timeout time.Duration, starting bool) error {
	if parent.Err() != nil {
		return errorf("Cancelled by the user.")
	}
	if callCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return errorf(fmt.Sprintf("%s did not answer %s within %.0f s.", s.Name, method, timeout.Seconds()))
	}
	if s.Spec.URL == "" {
		if s.cmd != nil && s.cmd.Process == nil {
			return errorf(fmt.Sprintf("Cannot start %s: %s", s.Spec.Command, unwrapExec(err)))
		}
		if errors.Is(err, sdk.ErrConnectionClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
			if text := s.ended(); text != "" {
				return errorf(text)
			}
		}
	} else if text := s.traceText(); text != "" {
		return errorf(text)
	}
	return errorf(fmt.Sprintf("%s: %s failed: %s", s.Name, method, rpcMessage(err)))
}

// rpcMessage is the server's own message of a JSON-RPC error, else the error.
func rpcMessage(err error) string {
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) {
		return rpc.Message
	}
	return err.Error()
}

func unwrapExec(err error) string {
	var perr *os.PathError
	if errors.As(err, &perr) {
		return perr.Op + " " + perr.Path + ": " + perr.Err.Error()
	}
	var eerr *exec.Error
	if errors.As(err, &eerr) {
		return eerr.Err.Error()
	}
	return err.Error()
}

// TestServer starts a server, lists its tools and ends it again (the settings'
// Test): "<info>: <n> tools (<names>)."
func TestServer(ctx context.Context, spec config.MCPServer, timeout time.Duration) (string, error) {
	server := NewServer(spec)
	if err := server.Start(ctx, timeout); err != nil {
		return "", err
	}
	defer server.Close()
	names := make([]string, len(server.Tools))
	for i, t := range server.Tools {
		names[i] = t.Name
	}
	list := strings.Join(names, ", ")
	if list == "" {
		list = "none"
	}
	label := server.Info
	if label == "" {
		label = spec.Name
	}
	return fmt.Sprintf("%s: %d tools (%s).", label, len(server.Tools), list), nil
}

// ---- stdio ------------------------------------------------------------------

// stdioTransport builds the command: the program found like find_command, its
// folder first on the PATH (npx starts `node` from its own folder), the
// server's env on top, the home folder as the working directory, its own
// process group.
func (s *Server) stdioTransport() (sdk.Transport, error) {
	program := findProgram(s.Spec.Command)
	cmd := progs.Command(program, s.Spec.Args...)
	env := os.Environ()
	if filepath.IsAbs(program) {
		env = append(env, "PATH="+filepath.Dir(program)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for _, kv := range s.Spec.EnvPairs() {
		env = append(env, kv.Key+"="+kv.Value)
	}
	cmd.Env = env
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	s.stderr = &tail{}
	cmd.Stderr = s.stderr
	cmd.WaitDelay = 2 * time.Second
	ownGroup(cmd)
	s.cmd = cmd
	// The SDK's own shutdown signals only the program itself (Windows: kills it); Close ends the whole
	// tree after closeGrace, so the SDK must wait longer than that.
	return &stdioTransport{server: s, inner: &sdk.CommandTransport{Command: cmd, TerminateDuration: 2 * closeGrace}}, nil
}

// stdioTransport is sdk.CommandTransport that tells the server its process id.
type stdioTransport struct {
	server *Server
	inner  *sdk.CommandTransport
}

func (t *stdioTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := t.inner.Connect(ctx)
	if err == nil && t.server.cmd.Process != nil {
		t.server.mu.Lock()
		t.server.pid = t.server.cmd.Process.Pid
		t.server.mu.Unlock()
	}
	return conn, err
}

// killNow ends the server's process group (a no-op for http and for a process
// that was reaped).
func (s *Server) killNow() {
	s.mu.Lock()
	pid, reaped := s.pid, s.reaped
	s.mu.Unlock()
	if pid > 0 && !reaped {
		killTree(pid)
	}
}

// ended is "<name> ended with exit code N:\n<stderr>" once the process is gone.
func (s *Server) ended() string {
	cs := func() *sdk.ClientSession { s.mu.Lock(); defer s.mu.Unlock(); return s.session }()
	if cs != nil {
		_ = cs.Close() // waits for the process; its exit code is known afterwards
	}
	if s.cmd == nil || s.cmd.ProcessState == nil {
		return ""
	}
	s.mu.Lock()
	s.reaped = true
	s.mu.Unlock()
	text := s.Name + " ended"
	if s.cmd.ProcessState.Exited() {
		text += fmt.Sprintf(" with exit code %d", s.cmd.ProcessState.ExitCode())
	}
	if detail := s.stderr.text(); detail != "" {
		return text + ":\n" + detail
	}
	return text + "."
}

// tail keeps the last StderrLines lines of a stream.
type tail struct {
	mu      sync.Mutex
	lines   []string
	partial string
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := t.partial + string(p)
	for {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			break
		}
		t.lines = append(t.lines, strings.TrimRight(text[:i], "\r"))
		if len(t.lines) > StderrLines {
			t.lines = t.lines[len(t.lines)-StderrLines:]
		}
		text = text[i+1:]
	}
	t.partial = text
	return len(p), nil
}

func (t *tail) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := append([]string(nil), t.lines...)
	if t.partial != "" {
		lines = append(lines, t.partial)
	}
	var kept []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	text := strings.Join(kept, "\n")
	if r := []rune(text); len(r) > 2000 {
		text = string(r[len(r)-2000:])
	}
	return text
}

// ---- Streamable HTTP --------------------------------------------------------

// httpTrace remembers what went wrong on the wire, for the texts the SDK's
// errors do not have (401 hint, unreachable host).
type httpTrace struct {
	mu   sync.Mutex
	text string
}

func (h *httpTrace) set(text string) { h.mu.Lock(); h.text = text; h.mu.Unlock() }

func (s *Server) traceReset() {
	if s.trace != nil {
		s.trace.set("")
	}
}

func (s *Server) traceText() string {
	if s.trace == nil {
		return ""
	}
	s.trace.mu.Lock()
	defer s.trace.mu.Unlock()
	return s.trace.text
}

// headerTransport adds the server's headers (they win over the defaults, as in
// Python) and records HTTP failures.
type headerTransport struct {
	base    http.RoundTripper
	headers []config.KV
	name    string
	url     string
	trace   *httpTrace
}

func (h *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for _, kv := range h.headers {
		req.Header.Set(kv.Key, kv.Value)
	}
	resp, err := h.base.RoundTrip(req)
	if err != nil {
		if req.Context().Err() == nil {
			reason := err.Error()
			var perr interface{ Unwrap() error }
			if errors.As(err, &perr) && perr.Unwrap() != nil {
				reason = perr.Unwrap().Error()
			}
			h.trace.set(fmt.Sprintf("Cannot reach %s: %s", h.url, reason))
		}
		return nil, err
	}
	if resp.StatusCode >= 400 && req.Method != http.MethodDelete {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		resp.Body = io.NopCloser(strings.NewReader(string(body)))
		detail := string(body)
		if r := []rune(detail); len(r) > 500 {
			detail = string(r[:500])
		}
		hint := ""
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			hint = " (the server needs authorization: put a token into the server's headers, e.g. " +
				"Authorization: Bearer …; OAuth logins are not supported)"
		}
		h.trace.set(fmt.Sprintf("%s: HTTP %d%s: %s", h.name, resp.StatusCode, hint, detail))
	}
	return resp, nil
}

func (s *Server) httpTransport() sdk.Transport {
	s.trace = &httpTrace{}
	client := &http.Client{Transport: &headerTransport{base: http.DefaultTransport, headers: s.Spec.HeaderPairs(),
		name: s.Name, url: s.Spec.URL, trace: s.trace}}
	return &sdk.StreamableClientTransport{
		Endpoint:   s.Spec.URL,
		HTTPClient: client,
		// Every message is a POST whose answer is JSON or an SSE stream; no
		// standalone GET stream and no reconnects (as the Python client).
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}
}
