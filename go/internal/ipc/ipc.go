// Package ipc is ipc.py: how a second start of the app, the hotkey command
// and the MCP bridge reach the running app (no GTK).
//
// Linux: a Unix socket (mode 0600, no token). Windows: 127.0.0.1:<random port>
// plus a random token, both recorded in the endpoint file; requests without
// the right token are dropped. A request is one JSON object and a newline:
// {"type": "show" | "hotkey" | "execute" | "mcp_tools" | "mcp_list", "token", ...}.
package ipc

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// MaxRequestBytes is app.MAX_REQUEST_BYTES (the code of an execute request is large).
const MaxRequestBytes = 2_000_000

// ReadTimeout is the 5 s a client has to send its request line (not for the answer).
const ReadTimeout = 5 * time.Second

// ConnectTimeout is the timeout of the quick clients (second start, hotkey).
const ConnectTimeout = 2 * time.Second

// Request types.
const (
	TypeShow     = "show"
	TypeHotkey   = "hotkey"
	TypeExecute  = "execute"
	TypeMCPTools = "mcp_tools"
	TypeMCPList  = "mcp_list"
)

// Request is one line. Only the fields of its type are used.
type Request struct {
	Type    string `json:"type"`
	Token   string `json:"token"`
	Session string `json:"session,omitempty"`
	Purpose string `json:"purpose,omitempty"`
	Code    string `json:"code,omitempty"`
	Target  string `json:"target,omitempty"`
	Tool    string `json:"tool,omitempty"`
}

// Handler is what the app implements. Show and Hotkey are called from the
// connection's goroutine and get no answer (the app must hand over to its UI
// thread itself); Execute and MCP block until the answer is ready (the user
// may take their time) and may be abandoned when ctx ends (client gone).
type Handler interface {
	Show()
	Hotkey()
	// Execute answers {"text": ...}; target "" means "chemotion".
	Execute(ctx context.Context, session, purpose, code, target, tool string) string
	// MCP answers a "mcp_tools" or "mcp_list" request with any JSON value.
	MCP(ctx context.Context, session, kind string) any
}

// Config says where the server listens. DefaultConfig() is the real one;
// tests pass their own paths.
type Config struct {
	// TCP selects 127.0.0.1:<random port> + token (Windows) over a Unix socket.
	TCP bool
	// Socket is the Unix socket path (not TCP).
	Socket string
	// EndpointFile records address and token (TCP only).
	EndpointFile string
}

// DefaultConfig is the platform's ipc.py behaviour with the paths of package paths.
func DefaultConfig() Config {
	return Config{TCP: runtime.GOOS == "windows", Socket: paths.SocketPath(), EndpointFile: paths.EndpointFile()}
}

// Endpoint is address and token of a running app, as recorded at its start.
// An empty address means none is recorded.
func (c Config) Endpoint() (address, token string) {
	if !c.TCP {
		return c.Socket, ""
	}
	raw, err := os.ReadFile(c.EndpointFile)
	if err != nil {
		return "", ""
	}
	var data struct {
		Address string `json:"address"`
		Token   string `json:"token"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return "", ""
	}
	return data.Address, data.Token
}

func dial(ctx context.Context, tcp bool, address string) (net.Conn, error) {
	network := "unix"
	if tcp {
		network = "tcp"
	}
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

// Send delivers a request that gets no answer (show, hotkey): the second
// start and the hotkey command. An error means no app runs (or it is unreachable).
func (c Config) Send(typ string) error {
	address, token := c.Endpoint()
	if address == "" {
		return errors.New("no running app")
	}
	ctx, cancel := context.WithTimeout(context.Background(), ConnectTimeout)
	defer cancel()
	conn, err := dial(ctx, c.TCP, address)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(ConnectTimeout))
	return writeLine(conn, Request{Type: typ, Token: token})
}

// Call sends a request and waits for its one-line JSON answer without a
// timeout (execute: until the card is decided); ctx cancels it. The answer is
// returned raw ({"text": ...} for execute).
func (c Config) Call(ctx context.Context, req Request) (json.RawMessage, error) {
	address, token := c.Endpoint()
	if address == "" {
		return nil, errors.New("no running app")
	}
	dctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
	conn, err := dial(dctx, c.TCP, address)
	cancel()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	req.Token = token
	if err := writeLine(conn, req); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("no answer: %w", err)
	}
	return json.RawMessage(strings.TrimSpace(string(line))), nil
}

func writeLine(w io.Writer, req Request) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

// Server is the app's end: Listen binds and records the endpoint, Close removes it.
type Server struct {
	cfg     Config
	handler Handler
	ln      net.Listener
	address string
	token   string

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// NewServer prepares a server; nothing is bound before Listen.
func NewServer(cfg Config, handler Handler) *Server {
	return &Server{cfg: cfg, handler: handler, conns: map[net.Conn]struct{}{}}
}

// Address and Token are valid after Listen (Token is empty for a Unix socket).
func (s *Server) Address() string { return s.address }
func (s *Server) Token() string   { return s.token }

// Listen binds the socket and starts accepting in the background.
func (s *Server) Listen() error {
	if s.cfg.TCP {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		s.token = base64.RawURLEncoding.EncodeToString(raw)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		s.ln = ln
		s.address = ln.Addr().String()
		if err := writePrivateJSON(s.cfg.EndpointFile, map[string]string{"address": s.address, "token": s.token}); err != nil {
			ln.Close()
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(s.cfg.Socket), 0o755); err != nil {
			return err
		}
		_ = os.Remove(s.cfg.Socket) // stale socket of a crashed instance
		ln, err := net.Listen("unix", s.cfg.Socket)
		if err != nil {
			return err
		}
		if err := os.Chmod(s.cfg.Socket, 0o600); err != nil {
			ln.Close()
			return err
		}
		s.ln = ln
		s.address = s.cfg.Socket
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

// Close stops listening, drops waiting connections and removes the endpoint
// (a Windows endpoint file only when it still holds this server's token).
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	for conn := range s.conns {
		conn.Close()
	}
	s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
	}
	s.wg.Wait()
	if s.cfg.TCP {
		if _, token := s.cfg.Endpoint(); token == s.token {
			_ = os.Remove(s.cfg.EndpointFile)
		}
	} else if s.address != "" {
		_ = os.Remove(s.address)
	}
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return // closed on quit
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			s.serve(conn)
			s.mu.Lock()
			delete(s.conns, conn)
			s.mu.Unlock()
		}()
	}
}

// readRequest reads one line of at most MaxRequestBytes; ok is false for
// anything that is not one JSON object.
func readRequest(conn net.Conn) (req Request, ok bool) {
	_ = conn.SetReadDeadline(time.Now().Add(ReadTimeout))
	reader := bufio.NewReaderSize(io.LimitReader(conn, MaxRequestBytes), 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return req, false
	}
	var raw map[string]any
	if json.Unmarshal(line, &raw) != nil || raw == nil {
		return req, false
	}
	if json.Unmarshal(line, &req) != nil {
		// a field of the wrong type: Python's str(request.get(..) or "") would
		// tolerate it; keep the fields that parse.
		for key, dest := range map[string]*string{"type": &req.Type, "token": &req.Token, "session": &req.Session,
			"purpose": &req.Purpose, "code": &req.Code, "target": &req.Target, "tool": &req.Tool} {
			if text, isText := raw[key].(string); isText {
				*dest = text
			}
		}
	}
	return req, true
}

func (s *Server) serve(conn net.Conn) {
	defer conn.Close()
	req, ok := readRequest(conn)
	if !ok {
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		return
	}
	switch req.Type {
	case TypeShow:
		s.handler.Show()
	case TypeHotkey:
		s.handler.Hotkey()
	case TypeExecute, TypeMCPTools, TypeMCPList:
		// The user may take their time; MCP servers may start: no timeout. The
		// client closing the connection abandons the request.
		_ = conn.SetReadDeadline(time.Time{})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { // a closed client reads as EOF
			var one [1]byte
			_, _ = conn.Read(one[:])
			cancel()
		}()
		var answer any
		if req.Type == TypeExecute {
			target := req.Target
			if target == "" {
				target = "chemotion"
			}
			answer = map[string]string{"text": s.handler.Execute(ctx, req.Session, req.Purpose, req.Code, target, req.Tool)}
		} else {
			answer = s.handler.MCP(ctx, req.Session, req.Type)
		}
		data, err := json.Marshal(answer)
		if err != nil {
			return
		}
		_, _ = conn.Write(append(data, '\n')) // the CLI may have been stopped meanwhile
	}
}

// writePrivateJSON writes atomically with mode 0600 (config.write_private_json).
func writePrivateJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".endpoint-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(name)
		return errors.Join(werr, cerr)
	}
	_ = os.Chmod(name, 0o600)
	if err := paths.Replace(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
