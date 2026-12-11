package headless

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// PanelSentence ends the app's answer text; a headless run has no card.
const PanelSentence = "\n\nThe user sees this output under the code in the conversation."

// readOnlyTimeout bounds the read-only check that goes into an approve event.
const readOnlyTimeout = 60 * time.Second

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// conversation is one in-memory conversation: an agent and its runtime.
type conversation struct {
	srv      *Server
	id       string
	exchange string
	runner   Runner
	agent    *agent.Agent

	promptMu sync.Mutex // one prompt at a time

	mu      sync.Mutex // guards the fields below
	errText string
	stopped bool
}

type newConversationParams struct {
	ExtraBody    map[string]any `json:"extra_body"`
	ReportOrigin string         `json:"report_origin"`
	// Subagents (G14): the model may use delegate_task; default true. false = no subagents.
	Subagents *bool `json:"subagents"`
	// ChemotionTools (G18): "auto" | "skill" | "mcp"; null = the config's chemotion_tools.
	ChemotionTools *string `json:"chemotion_tools"`
	// ChemotionExtendedTools: also the extended tools; null = the config's setting.
	ChemotionExtendedTools *bool `json:"chemotion_extended_tools"`
}

// chemotionCatalog is agent.ChemotionTools over the shared catalog: the visible tools, rendered
// through chemmcp.Render (which refuses hidden ones).
type chemotionCatalog struct {
	src      chemmcp.Source
	all      []chemmcp.Tool
	extended bool
}

func (c chemotionCatalog) Tools() []chemmcp.Tool { return chemmcp.Visible(c.all, c.extended) }

func (c chemotionCatalog) Render(ctx context.Context, name string, args map[string]any) (string, error) {
	return chemmcp.Render(ctx, c.src, c.all, name, args, c.extended)
}

// chemotionMode resolves the conversation's tool mode: the catalog adapter in MCP mode, else nil.
func (s *Server) chemotionMode(ctx context.Context, sess *session, p newConversationParams) (agent.ChemotionTools, *failure) {
	mode := sess.cfg.ChemotionTools
	if p.ChemotionTools != nil {
		mode = *p.ChemotionTools
	}
	switch mode {
	case "skill":
		return nil, nil
	case "auto", "mcp", "":
	default:
		return nil, fail(KindProtocol, fmt.Sprintf("chemotion_tools must be auto, skill or mcp, not %q", mode))
	}
	src, all, err := sess.catalog(ctx)
	if err != nil || len(all) == 0 {
		if mode == "mcp" {
			why := "chemotion_api " + sess.tag + " has no MCP tool catalog"
			if err != nil {
				why = "the MCP tool catalog of chemotion_api " + sess.tag + " cannot be listed: " + err.Error()
			}
			return nil, fail(KindConfig, "chemotion_tools \"mcp\" is not possible: "+why+" (use \"auto\" or \"skill\")")
		}
		if err != nil {
			s.log.Warn("chemotion_api MCP catalog", "error", err)
		}
		return nil, nil
	}
	extended := sess.cfg.ChemotionExtendedTools
	if p.ChemotionExtendedTools != nil {
		extended = *p.ChemotionExtendedTools
	}
	return chemotionCatalog{src: src, all: all, extended: extended}, nil
}

// MaxSubagents is how many subagents run at once in a headless conversation.
const MaxSubagents = 3

func (s *Server) newConversation(ctx context.Context, raw json.RawMessage) (any, *failure) {
	sess, f := s.session()
	if f != nil {
		return nil, f
	}
	var p newConversationParams
	if f := decode(raw, &p); f != nil {
		return nil, f
	}
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped {
		return nil, fail(KindProtocol, "the program is shutting down")
	}
	chem, f := s.chemotionMode(ctx, sess, p)
	if f != nil {
		return nil, f
	}
	id := newID()
	exchange := filepath.Join(sess.exchangeDir, id)
	runner, err := s.deps.NewRunner(sess.cfg, executor.ConversationInfo{ID: id, ExchangeDir: exchange}, executor.Options{
		Tag: sess.tag, Workspace: sess.workspace, Checker: sess.sharedChecker(), Logger: s.log})
	if err != nil {
		kind := KindInternal
		if err == executor.ErrJupyterRequired {
			kind = KindJupyter
		}
		return nil, fail(kind, err.Error())
	}
	c := &conversation{srv: s, id: id, exchange: exchange, runner: runner}
	cfg := sess.cfg
	// No save_lesson (a prompt, maybe from an untrusted document, must not write into the lessons
	// every desktop conversation reads), no job tools, and a prompt that knows there is no window.
	// Without `jupyter` the agent gets no execute_jupyter, no exchange folder and the prompt for that
	// case, as headless.py's jupyter=False did (the executor still runs its code in a kernel, T20).
	agentExchange, skills := "", ""
	if sess.jupyter {
		agentExchange, skills = exchange, sess.skillsDir
	}
	subagents := p.Subagents == nil || *p.Subagents
	promptOptions := prompts.Options{Workspace: sess.workspace, Jupyter: sess.jupyter, Exchange: agentExchange,
		SkillsDir: skills, Developer: cfg.DeveloperMode, Headless: true, ChemotionMCP: chem != nil}
	childOptions := promptOptions
	promptOptions.Subagents = subagents
	prompt := prompts.SystemPrompt(promptOptions)
	opts := agent.Options{
		URL: cfg.AIURL, Token: cfg.AIToken, Model: cfg.AIModel, SystemPrompt: prompt, Execute: c,
		OnEvent: c.onEvent, Exchange: agentExchange, Headless: true, Workspace: sess.workspace, SkillsDir: skills,
		Developer: cfg.DeveloperMode, ExtraBody: p.ExtraBody, ReportOrigin: p.ReportOrigin,
	}
	if chem != nil {
		opts.Chemotion = chem // the agent derives the tool list and prompt flags from it
		opts.HistoryTurns = executor.HistoryTurnsToolMode
	}
	toolMode := "skill"
	if chem != nil {
		toolMode = "mcp"
	}
	if subagents {
		opts.MaxSubagents = MaxSubagents
		opts.SubagentPrompt = func(sub agent.Subagent) string {
			o := childOptions
			o.SubagentIndex, o.SubagentTask = sub.Index, sub.Task
			o.Developer = false // a child has no report_api_bug (agent.newChild)
			return prompts.SystemPrompt(o)
		}
	}
	if cfg.DeveloperMode {
		opts.ReportAPIBug = func(args map[string]any, origin string) string {
			return tools.ReportAPIBug(args, cfg, issues.Options{Workspace: sess.workspace, Origin: origin}, nil)
		}
	}
	c.agent = agent.New(opts)
	s.mu.Lock()
	s.convs[id] = c
	s.mu.Unlock()
	if !sess.jupyter {
		return map[string]any{"conversation": id, "exchange": nil, "notebook_url": "", "chemotion_tools": toolMode}, nil
	}
	return map[string]any{"conversation": id, "exchange": exchange, "notebook_url": runner.NotebookURL(), "chemotion_tools": toolMode}, nil
}

// onEvent keeps the outcome of the turn and passes warnings and status on to the wrapper.
func (c *conversation) onEvent(kind string, data any) {
	switch kind {
	case "error":
		c.mu.Lock()
		c.errText = fmt.Sprint(data)
		c.mu.Unlock()
	case "stopped":
		c.mu.Lock()
		c.stopped = true
		c.mu.Unlock()
	case "warning", "status":
		c.srv.w.event(kind, map[string]any{"text": fmt.Sprint(data), "conversation": c.id})
	case agent.EventSubagentStart:
		if sub, ok := data.(agent.Subagent); ok {
			c.subagentEvent(sub, "running", "", "")
		}
	case agent.EventSubagentEnd:
		if r, ok := data.(agent.SubagentResult); ok {
			state := map[string]string{"done": "done", "error": "failed"}[r.Outcome]
			if state == "" {
				state = "stopped"
			}
			c.subagentEvent(r.Sub, state, r.Answer, r.Error)
		}
	}
}

// subagentEvent sends a `subagent` event (G14).
func (c *conversation) subagentEvent(sub agent.Subagent, state, answer, errText string) {
	c.srv.w.event("subagent", map[string]any{"conversation": c.id, "id": sub.ID, "index": sub.Index, "task": sub.Task,
		"state": state, "answer": answer, "error": errText})
}

// subagentField is the "subagent" member of approve and execution events: the call's subagent or null.
func subagentField(ctx context.Context) any {
	_, sub := agent.CallFrom(ctx)
	if sub == nil {
		return nil
	}
	return map[string]any{"id": sub.ID, "index": sub.Index, "task": sub.Task}
}

// chemotionFields are the tool, arguments and effect members of approve and execution events: the
// chemotion_ call on ctx (name without prefix), else all null.
func chemotionFields(ctx context.Context) (name, args, effect, via any) {
	call, ok := agent.ChemotionCallFrom(ctx)
	if !ok {
		return nil, nil, nil, nil
	}
	var a any
	if call.Arguments != nil {
		a = call.Arguments
	} else {
		a = map[string]any{}
	}
	if call.Operation != "" { // G19: run_*_operation: the operation is the tool, the wrapper is operation_via
		return call.Operation, a, call.Effect, call.Name
	}
	return call.Name, a, call.Effect, nil
}

// cancel ends the running prompt (and rejects the code waiting for approval).
func (c *conversation) cancel() {
	if c.agent != nil {
		c.agent.Cancel()
	}
}

func (c *conversation) close(ctx context.Context) {
	if err := c.runner.Close(ctx); err != nil {
		c.srv.log.Warn("closing a conversation", "conversation", c.id, "error", err)
	}
}

type promptParams struct {
	Conversation string   `json:"conversation"`
	Text         string   `json:"text"`
	Attachments  []string `json:"attachments"`
}

func (s *Server) prompt(raw json.RawMessage) (any, *failure) {
	var p promptParams
	if f := decode(raw, &p); f != nil {
		return nil, f
	}
	c, f := s.conversation(p.Conversation)
	if f != nil {
		return nil, f
	}
	for _, a := range p.Attachments {
		if !filepath.IsAbs(a) {
			return nil, fail(KindProtocol, "attachments must be absolute paths: "+a)
		}
		if _, err := os.Stat(a); err != nil {
			return nil, fail(KindProtocol, "attachment not found: "+a)
		}
	}
	if s.isStopped() { // the input ended while this prompt waited in line: nobody reads its answer
		return nil, fail(KindStopped, "The conversation was stopped.")
	}
	if !c.promptMu.TryLock() {
		return nil, fail(KindProtocol, "This conversation is already processing a prompt")
	}
	defer c.promptMu.Unlock()
	return c.run(p)
}

func (c *conversation) run(p promptParams) (any, *failure) {
	c.mu.Lock()
	c.errText, c.stopped = "", false
	c.mu.Unlock()
	start := len(c.agent.Messages())
	c.agent.Send(p.Text, p.Attachments)
	c.mu.Lock()
	errText, stopped := c.errText, c.stopped
	c.mu.Unlock()
	if errText != "" {
		return nil, fail(KindAgent, errText)
	}
	if stopped {
		return nil, fail(KindStopped, "The conversation was stopped.")
	}
	messages := c.agent.Messages()
	for i := len(messages) - 1; i >= start && i >= 0; i-- {
		m := messages[i]
		if m["role"] == "assistant" && len(toolCalls(m)) == 0 {
			return map[string]any{"answer": agent.MessageText(m["content"])}, nil
		}
	}
	return map[string]any{"answer": ""}, nil
}

func toolCalls(m agent.Message) []any {
	calls, _ := m["tool_calls"].([]any)
	if calls == nil {
		if typed, ok := m["tool_calls"].([]agent.Message); ok {
			for _, t := range typed {
				calls = append(calls, t)
			}
		}
	}
	return calls
}

// Execute is agent.Executor: ask the caller, run, answer. After every call an `execution` event goes
// to the wrapper (the evals' list of executions).
func (c *conversation) Execute(ctx context.Context, purpose, code, target, tool string) string {
	started := time.Now()
	toolName, toolArgs, effect, via := chemotionFields(ctx)
	req := executor.Request{Purpose: purpose, Code: code, Target: target, Tool: tool}
	ran, ok := false, false
	var answer string
	switch {
	case ctx.Err() != nil:
		answer = executor.StoppedText
	case !c.approve(ctx, req):
		if ctx.Err() != nil {
			answer = executor.StoppedText
		} else {
			answer = executor.NotApprovedText
		}
	default:
		ran = true
		res := c.runner.Run(ctx, req)
		ok = res.OK
		answer = HeadlessAnswer(req, res)
	}
	c.srv.w.event("execution", map[string]any{"conversation": c.id, "target": target, "purpose": purpose, "code": code,
		"seconds": time.Since(started).Seconds(), "ran": ran, "ok": ok, "answer": answer,
		"subagent": subagentField(ctx), "tool": toolName, "arguments": toolArgs, "effect": effect, "operation_via": via})
	return answer
}

// HeadlessAnswer is the app's answer text without its last sentence: there is no card.
func HeadlessAnswer(req executor.Request, res executor.Result) string {
	return strings.TrimSuffix(executor.AnswerText(req, res), PanelSentence)
}

// approve sends the approve event and waits for the wrapper's answer, a cancel or the end of the input.
func (c *conversation) approve(ctx context.Context, req executor.Request) bool {
	s := c.srv
	toolName, toolArgs, effect, via := chemotionFields(ctx)
	readOnly := false
	// A chemotion_ tool the catalog marks as changing data is never read-only, whatever the heuristic says.
	e, _ := effect.(string)
	changes := e == chemmcp.EffectWrite || e == chemmcp.EffectDestructive
	// D1 (G20): the catalog's "read" is trusted: no heuristic check for such a call (a guessed one,
	// see agent.ChemotionCall.Guessed, is checked like plain code).
	call, _ := agent.ChemotionCallFrom(ctx)
	if e == chemmcp.EffectRead && req.Target == executor.TargetChemotion && !call.Guessed {
		readOnly = true
	} else if !changes && (req.Target == executor.TargetChemotion || req.Target == executor.TargetJupyter) {
		rctx, cancel := context.WithTimeout(ctx, readOnlyTimeout)
		ro, _, err := c.runner.ReadOnly(rctx, req.Code)
		cancel()
		readOnly = err == nil && ro
		if err != nil {
			s.log.Warn("read-only check failed; the code counts as not read-only", "error", err)
		}
	}
	answers := make(chan bool, 1)
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return false
	}
	s.approvalN++
	id := s.approvalN
	s.approvals[id] = answers
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.approvals, id)
		s.mu.Unlock()
	}()
	s.w.event("approve", map[string]any{"request": id, "conversation": c.id, "purpose": req.Purpose, "code": req.Code,
		"target": req.Target, "read_only": readOnly, "subagent": subagentField(ctx),
		"tool": toolName, "arguments": toolArgs, "effect": effect, "operation_via": via})
	select {
	case ok := <-answers:
		return ok
	case <-ctx.Done():
		return false
	}
}

// ---- state ------------------------------------------------------------------------------------

func (s *Server) state(raw json.RawMessage) (any, *failure) {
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
	messages := c.agent.Messages()
	if len(messages) > 0 && messages[0]["role"] == "system" {
		messages = messages[1:]
	}
	messages = agent.WithoutImages(messages, agent.ImageGone)
	usage := c.agent.Usage()
	if usage == nil {
		usage = []agent.UsageEntry{}
	}
	return map[string]any{"messages": messages, "usage": usage}, nil
}
