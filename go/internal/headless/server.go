package headless

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Runner is one conversation's runtime as the server uses it (executor.Executor; a fake in tests).
type Runner interface {
	// Run runs a decided request.
	Run(ctx context.Context, req executor.Request) executor.Result
	// ReadOnly says whether code only reads (a kernel that never runs snippets decides).
	ReadOnly(ctx context.Context, code string) (bool, string, error)
	// NotebookURL is the conversation's notebook in JupyterLab.
	NotebookURL() string
	// Close shuts the kernels down.
	Close(ctx context.Context) error
}

// remover is what a Runner may offer to delete its folder on the server (run_code's throwaway one).
type remover interface {
	RemoveFolder(ctx context.Context) error
}

// Checker is the one read-only checker of the process.
type Checker interface {
	tools.ReadOnlyChecker
	Close(ctx context.Context) error
}

// Deps are the parts the tests replace.
type Deps struct {
	// Version is what `start` and --version report.
	Version string
	// LoadSaved is the desktop app's saved config (start with config null); the Map is the raw
	// settings for the problem checks.
	LoadSaved func() (config.Config, *config.Map, error)
	// ServerELN reads the ELN version of the server (its /about page).
	ServerELN func(ctx context.Context, url string, verifyTLS bool) (string, error)
	// ListTags lists the chemotionapi releases.
	ListTags func(ctx context.Context, cfg config.Config) ([]string, error)
	// Install puts a release on the JupyterLab server and into the workspace (settingsform.Install).
	Install func(ctx context.Context, o settingsform.InstallOptions) (bool, string)
	// NewRunner makes a conversation's runtime (default executor.New).
	NewRunner func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error)
	// NewChecker makes the read-only checker (default executor.NewChecker on cfg's JupyterLab).
	NewChecker func(cfg config.Config) Checker
	// NewCatalog makes the chemotion_api MCP catalog of release tag (default executor.NewCatalog on
	// cfg's JupyterLab, its own kernel); only used when the workspace's release has one.
	NewCatalog func(cfg config.Config, tag string) chemmcp.Source
	// Workspace is the default workspace folder ("" = paths.WorkspaceDir()).
	Workspace string
	// SkillsDir is the app's own skills folder ("" = settingsform.SkillsDir()).
	SkillsDir string
	// Log gets problems that are not part of an answer (stderr); nil = discarded.
	Log *slog.Logger
}

// Server speaks the protocol on one input and one output.
type Server struct {
	deps Deps
	w    *writer
	log  *slog.Logger
	tags *apiversions.Client

	mu        sync.Mutex // guards the fields below
	sess      *session
	convs     map[string]*conversation
	approvals map[int]chan bool
	approvalN int
	stopped   bool // the input ended or shutdown came: everything running is cancelled
}

// NewServer makes a server writing protocol lines to out.
func NewServer(deps Deps, out io.Writer) *Server {
	s := &Server{deps: deps, w: &writer{out: out}, convs: map[string]*conversation{}, approvals: map[int]chan bool{}}
	s.log = deps.Log
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s.deps = withDefaults(s.deps)
	return s
}

// queue is the unbounded list of requests the reader hands to the handler loop.
type queue struct {
	mu    sync.Mutex
	cond  *sync.Cond
	items []request
	done  bool
}

func newQueue() *queue {
	q := &queue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *queue) push(r request) {
	q.mu.Lock()
	q.items = append(q.items, r)
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *queue) finish() {
	q.mu.Lock()
	q.done = true
	q.mu.Unlock()
	q.cond.Broadcast()
}

// pop waits for the next request; ok is false once the input has ended and the list is empty.
func (q *queue) pop() (request, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.done {
		q.cond.Wait()
	}
	if len(q.items) == 0 {
		return request{}, false
	}
	r := q.items[0]
	q.items = q.items[1:]
	return r, true
}

// Run serves until `shutdown`, the end of in, or ctx is done; it returns the exit code. Requests are
// handled in order, except `prompt`, which runs on its own goroutine (one at a time per conversation)
// so that `state`, `run_code`, other conversations' prompts etc. are answered meanwhile — an approve
// callback that reads the conversation's state must not wait for the prompt that waits for it, and
// threads with separate conversations run in parallel as with the Python headless. `cancel` and
// `approve` are handled by the reader at once.
func (s *Server) Run(ctx context.Context, in io.Reader) int {
	q := newQueue()
	go s.read(ctx, in, q)
	var prompts sync.WaitGroup
	end := func() {
		s.cancelAll() // running prompts end as stopped
		prompts.Wait()
		s.shutdown()
	}
	for {
		r, ok := q.pop()
		if !ok {
			break
		}
		if r.Method == "shutdown" {
			end()
			s.w.respond(r.ID, nil)
			return 0
		}
		if r.Method == "prompt" {
			prompts.Add(1)
			go func() {
				defer prompts.Done()
				s.handle(ctx, r)
			}()
			continue
		}
		s.handle(ctx, r)
		if ctx.Err() != nil {
			break
		}
	}
	end()
	return 0
}

// read is the reader goroutine.
func (s *Server) read(ctx context.Context, in io.Reader, q *queue) {
	defer q.finish()
	defer s.cancelAll() // the input is gone: nobody can approve or read an answer
	go func() {
		<-ctx.Done()
		s.cancelAll()
		q.finish()
	}()
	reader := bufio.NewReaderSize(in, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if text := bytes.TrimSpace(line); len(text) > 0 {
			var r request
			if jerr := json.Unmarshal(text, &r); jerr != nil {
				s.w.respondError(json.RawMessage("null"), fail(KindProtocol, "not a JSON request: "+jerr.Error()))
			} else {
				s.route(r, q)
			}
		}
		if err != nil {
			return
		}
	}
}

// route handles approve and cancel at once; the rest waits in line.
func (s *Server) route(r request, q *queue) {
	switch r.Method {
	case "approve":
		s.approved(r)
	case "cancel":
		s.cancel(r)
	default:
		q.push(r)
	}
}

func (s *Server) approved(r request) {
	var p struct {
		Request int  `json:"request"`
		OK      bool `json:"ok"`
	}
	if err := json.Unmarshal(r.Params, &p); err != nil {
		if r.hasID() {
			s.w.respondError(r.ID, fail(KindProtocol, "approve: "+err.Error()))
		}
		return
	}
	s.mu.Lock()
	ch := s.approvals[p.Request]
	delete(s.approvals, p.Request)
	s.mu.Unlock()
	if ch != nil {
		ch <- p.OK // buffered: never blocks
	} else {
		s.log.Warn("approve for an unknown request", "request", p.Request)
	}
	if r.hasID() {
		s.w.respond(r.ID, nil)
	}
}

func (s *Server) cancel(r request) {
	var p struct {
		Conversation string `json:"conversation"`
	}
	if err := json.Unmarshal(r.Params, &p); err != nil {
		s.w.respondError(r.ID, fail(KindProtocol, "cancel: "+err.Error()))
		return
	}
	s.mu.Lock()
	c := s.convs[p.Conversation]
	s.mu.Unlock()
	if c == nil {
		s.w.respondError(r.ID, fail(KindProtocol, "unknown conversation "+p.Conversation))
		return
	}
	c.cancel()
	s.w.respond(r.ID, nil)
}

// cancelAll stops every running prompt (the input ended or the process is told to stop).
func (s *Server) cancelAll() {
	s.mu.Lock()
	s.stopped = true
	convs := make([]*conversation, 0, len(s.convs))
	for _, c := range s.convs {
		convs = append(convs, c)
	}
	s.mu.Unlock()
	for _, c := range convs {
		c.cancel()
	}
}

// isStopped says whether the input ended or shutdown came (queued requests must not start work).
func (s *Server) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// shutdown ends the conversations (their kernels), run_code's runtime and the checker.
func (s *Server) shutdown() {
	s.cancelAll()
	s.mu.Lock()
	convs := s.convs
	s.convs = map[string]*conversation{}
	sess := s.sess
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, c := range convs {
		wg.Add(1)
		go func() { defer wg.Done(); c.close(ctx) }()
	}
	wg.Wait()
	if sess != nil {
		sess.close(ctx, s.log)
	}
}

// handle answers one request.
func (s *Server) handle(ctx context.Context, r request) {
	if !r.hasID() {
		s.log.Warn("request without id ignored", "method", r.Method)
		return
	}
	var result any
	var err *failure
	func() {
		defer func() {
			if p := recover(); p != nil {
				s.log.Error("panic", "method", r.Method, "panic", p)
				err = fail(KindInternal, fmt.Sprint("panic: ", p))
			}
		}()
		result, err = s.dispatch(ctx, r)
	}()
	if err != nil {
		s.w.respondError(r.ID, err)
		return
	}
	s.w.respond(r.ID, result)
}

func (s *Server) dispatch(ctx context.Context, r request) (any, *failure) {
	switch r.Method {
	case "start":
		return s.start(ctx, r.Params)
	case "new_conversation":
		return s.newConversation(ctx, r.Params)
	case "prompt":
		return s.prompt(r.Params)
	case "state":
		return s.state(r.Params)
	case "close":
		return s.closeConversation(ctx, r.Params)
	case "run_code":
		return s.runCode(ctx, r.Params)
	}
	return nil, fail(KindProtocol, fmt.Sprintf("unknown method %q", r.Method))
}

// decode reads params into v ("" or null = no parameters).
func decode(raw json.RawMessage, v any) *failure {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fail(KindProtocol, "bad parameters: "+err.Error())
	}
	return nil
}

func (s *Server) session() (*session, *failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil {
		return nil, fail(KindProtocol, "start has not been called")
	}
	return s.sess, nil
}

func (s *Server) conversation(id string) (*conversation, *failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.convs[id]
	if c == nil {
		return nil, fail(KindProtocol, "unknown conversation "+id)
	}
	return c, nil
}

func (s *Server) closeConversation(ctx context.Context, raw json.RawMessage) (any, *failure) {
	var p struct {
		Conversation string `json:"conversation"`
	}
	if f := decode(raw, &p); f != nil {
		return nil, f
	}
	c, f := s.conversation(p.Conversation)
	if f != nil {
		return nil, f
	}
	s.mu.Lock()
	delete(s.convs, p.Conversation)
	s.mu.Unlock()
	c.cancel()
	c.close(ctx)
	return nil, nil
}
