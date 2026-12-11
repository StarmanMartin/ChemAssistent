package agent

// The agent loop: a port of agent.py's class Agent. One Agent is one
// conversation. Send/Retry run in the caller's goroutine (the app starts them
// in one, like Python's worker thread) and report through OnEvent:
//
//	("text", string)     streamed answer text
//	("thinking", nil)    the model reasons before answering
//	("tool", string)     a read-only tool ran (summary)
//	("image", map)       view_page showed the model an image: summary, data
//	                     ([]byte), mime, path
//	("status", string)   a longer wait (MCP servers starting)
//	("warning", string)  something the user should know (MCP start problem,
//	                     a model that cannot see images)
//	("done", nil)        the answer to this message is complete
//	("error", string)
//	("stopped", nil)     Cancel ended the turn
//
// Cancel may be called from any goroutine.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Executor runs the code of execute_python (target "chemotion"),
// execute_jupyter ("jupyter"), start_jupyter_job ("job") and the MCP tools
// ("mcp" with tool = the agent's tool name; "mcp-add"/"mcp-remove" for the
// admin tools, code = the settings entry / {"name": ...} as JSON). It asks the
// user (or the approval function), runs the code and returns the text for the
// model; it must return when ctx is cancelled.
type Executor interface {
	Execute(ctx context.Context, purpose, code, target, tool string) string
}

// ExecutorFunc is an Executor as a function.
type ExecutorFunc func(ctx context.Context, purpose, code, target, tool string) string

// Execute calls f.
func (f ExecutorFunc) Execute(ctx context.Context, purpose, code, target, tool string) string {
	return f(ctx, purpose, code, target, tool)
}

// MCPHub is the conversation's MCP servers (mcp_client.McpHub).
type MCPHub interface {
	// Waiting reports whether servers still have to be started.
	Waiting() bool
	// Start starts them and returns one problem text per failure.
	Start(ctx context.Context) []string
	// OpenAITools are the servers' tools in the OpenAI form (names "mcp__<server>__<tool>").
	OpenAITools() []map[string]any
	// Has reports whether name is one of them.
	Has(name string) bool
	// Describe is the answer of list_mcp_servers.
	Describe() string
}

// Options configure an Agent. Python takes a Config and module globals; here
// everything is a value.
type Options struct {
	// Client is the endpoint (URL, token, transport); nil = built from URL/Token.
	Client     *Client
	URL, Token string
	Model      string
	// SystemPrompt is the first message.
	SystemPrompt string
	// Execute runs code (see Executor).
	Execute Executor
	// OnEvent receives the events listed above (may be nil).
	OnEvent func(kind string, data any)
	// AutoRun is the auto-run mode (off, readonly, always); unknown = off.
	AutoRun string
	// Exchange is the conversation's exchange folder; non-empty = JupyterLab is on.
	Exchange string
	// Jobs is the text of the jupyter_jobs tool (nil: the tool is unknown).
	Jobs func() string
	// Headless: no save_lesson, no job tools, the approval function decides.
	Headless bool
	// MCP is the conversation's hub (nil = none).
	MCP MCPHub
	// Vision: whether the model takes images; nil = unknown (treated as yes
	// until the server refuses one).
	Vision *bool
	// Workspace is the workspace the file tools read; SkillsDir the app's own
	// skills (readable with JupyterLab on); HistoryAccess/HistoryDir the saved
	// conversations (HistoryDir "" = paths.HistoryDir()).
	Workspace, SkillsDir string
	HistoryAccess        bool
	HistoryDir           string
	// Developer is the developer mode (report_api_bug is offered).
	Developer bool
	// ExtraBody is merged into every request (evals: {"cache": {"no-cache": true}}).
	ExtraBody map[string]any
	// ReportOrigin names who found a reported bug (evals set their own).
	ReportOrigin string
	// MaxRounds overrides tools.MaxRounds (tests).
	MaxRounds int

	// Lessons is the save_lesson tool: args = the call's arguments (key, topic,
	// text, remove); returns the answer. A text starting with "Lesson " (saved or
	// removed) also becomes a "tool" event. Wire: tools' SaveLesson handler.
	// nil = the tool is unknown.
	Lessons func(args map[string]any) string
	// ReportAPIBug is the report_api_bug tool (only with Developer): args =
	// title, description; origin = ReportOrigin. nil = unknown.
	ReportAPIBug func(args map[string]any, origin string) string

	// MaxSubagents (G14): the number of subagents that run at once; 0 = no delegate_task tool.
	MaxSubagents int
	// HistoryTurns (G19): tool results older than the last HistoryTurns user turns are shortened in
	// requests (stored messages stay complete); 0 = never.
	HistoryTurns int
	// SubagentPrompt is a subagent's system prompt; nil = this agent's SystemPrompt plus a short addendum.
	SubagentPrompt func(Subagent) string
	// Subagent is set in a child agent (made by delegate_task): no delegate_task, save_lesson or MCP
	// admin tools, and every execute call carries it (CallFrom).
	Subagent *Subagent
	// Chemotion (G18): chemotion_api's MCP tools offered as chemotion_<name> tools (also to
	// children); nil = skill mode.
	Chemotion ChemotionTools
}

// Agent is one conversation.
type Agent struct {
	opts   Options
	client *Client

	mu            sync.Mutex // guards the fields below
	messages      []Message
	usage         []UsageEntry
	model         string
	vision        *bool
	autoRun       string
	tools         []tools.Tool
	mcpAdmin      bool
	invalidNames  map[string]string // call id -> the original name of an invalid_tool_name call (G20)
	failedRun     bool
	busy          bool
	attachments   []string
	pending       []PendingImage
	callID        string
	sandbox       *tools.Sandbox
	jupyter       bool
	dropReasoning bool
	subCount      int              // subagents started in this conversation
	subIDs        map[string]bool  // the subagent IDs used in this conversation (unique, see Subagent)
	subSem        chan struct{}    // at most MaxSubagents run at once
	onUsage       func(UsageEntry) // a child reports each completion to its parent

	cancelMu  sync.Mutex
	cancelFn  context.CancelFunc
	cancelled atomic.Bool
}

// New starts a conversation with the system prompt as its first message.
func New(o Options) *Agent {
	a := &Agent{opts: o, model: o.Model, vision: o.Vision, jupyter: o.Exchange != ""}
	a.client = o.Client
	if a.client == nil {
		a.client = &Client{URL: o.URL, Token: o.Token}
	}
	a.autoRun = validMode(o.AutoRun)
	if o.MaxSubagents > 0 && o.Subagent == nil {
		a.subSem = make(chan struct{}, o.MaxSubagents)
	}
	a.tools = a.buildTools()
	a.messages = []Message{{"role": "system", "content": o.SystemPrompt}}
	historyDir := o.HistoryDir
	if historyDir == "" && o.HistoryAccess {
		historyDir = paths.HistoryDir()
	}
	workspace := o.Workspace
	if workspace == "" { // like Python's WORKSPACE_DIR, never the process's working directory
		workspace = paths.WorkspaceDir()
	}
	a.sandbox = tools.NewSandbox(workspace, o.SkillsDir, o.HistoryAccess, historyDir)
	if o.Exchange != "" {
		os.MkdirAll(o.Exchange, 0o755)
		a.sandbox.AddRoot(o.Exchange)
		// The calculation skills are about execute_jupyter code.
		if o.SkillsDir != "" {
			if info, err := os.Stat(o.SkillsDir); err == nil && info.IsDir() {
				a.sandbox.AddRoot(o.SkillsDir)
			}
		}
	}
	return a
}

func validMode(mode string) string {
	for _, m := range config.AutoRunModes {
		if m == mode {
			return mode
		}
	}
	return "off"
}

// buildTools is the tool list for the current mode and vision (a.mu held or
// not yet shared).
func (a *Agent) buildTools() []tools.Tool {
	return tools.BuildTools(tools.Options{Mode: a.autoRun, Jupyter: a.jupyter, Developer: a.opts.Developer,
		Headless: a.opts.Headless, Vision: a.vision == nil || *a.vision,
		Subagents: a.canDelegate(), Subagent: a.opts.Subagent != nil, ChemotionMCP: a.opts.Chemotion != nil})
}

func (a *Agent) emit(kind string, data any) {
	if a.opts.OnEvent != nil {
		a.opts.OnEvent(kind, data)
	}
}

// SetAutoRun switches the auto-run mode mid-conversation (the header menu);
// the changed tool description goes out with the next request.
func (a *Agent) SetAutoRun(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.autoRun = validMode(mode)
	a.tools = a.buildTools()
}

// SetModel switches the model mid-conversation; the next request uses it.
// Reasoning only goes back to the model that wrote it (DeepSeek wants it,
// other backends may refuse the field); the loop drops it before the next request.
func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
	a.dropReasoning = true
}

// Model is the current model.
func (a *Agent) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

// SetVision tells whether the current model takes images (the app learns it
// with the model list, possibly after the conversation started).
func (a *Agent) SetVision(vision *bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setVision(vision)
}

func (a *Agent) setVision(vision *bool) {
	a.vision = vision
	a.tools = a.buildTools()
}

// Vision is what the agent knows about image support (nil = unknown).
func (a *Agent) Vision() *bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.vision
}

// Messages is a copy of the message list. Each message map and a list content
// are copied too: the loop changes them in place (reasoning dropped after
// SetModel, old images pruned), possibly while the app encodes this copy.
func (a *Agent) Messages() []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Message, len(a.messages))
	for i, message := range a.messages {
		out[i] = copyMessage(message)
	}
	return out
}

// copyMessage copies a message map and its list content (one level deep).
func copyMessage(message Message) Message {
	if message == nil {
		return nil
	}
	copied := make(Message, len(message))
	for k, v := range message {
		copied[k] = v
	}
	switch parts := message["content"].(type) {
	case []any:
		copied["content"] = append([]any(nil), parts...)
	case []Message:
		copied["content"] = append([]Message(nil), parts...)
	}
	return copied
}

// Usage is one entry per chat completion so far.
func (a *Agent) Usage() []UsageEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]UsageEntry(nil), a.usage...)
}

// CurrentCallID is the id of the tool call being dispatched ("" outside a call).
func (a *Agent) CurrentCallID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.callID
}

// Busy reports whether a turn is running.
func (a *Agent) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

// Roots are what the file tools may read.
func (a *Agent) Roots() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.sandbox.Roots...)
}

// Attachments are the files and folders the user attached (a part of Roots);
// the app saves them with the conversation.
func (a *Agent) Attachments() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.attachments...)
}

// ToolDefinitions are what the next request offers: the built-in tools, the MCP
// servers' and, in a "/mcp" turn, the MCP admin tools (current_tools).
func (a *Agent) ToolDefinitions() []tools.Tool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentTools()
}

func (a *Agent) currentTools() []tools.Tool {
	list := append([]tools.Tool(nil), a.tools...)
	list = append(list, a.chemotionCoreDefs()...)
	if a.opts.MCP != nil {
		list = append(list, a.opts.MCP.OpenAITools()...)
		if a.mcpAdmin {
			list = append(list, tools.MCPAdminTools()...)
		}
	}
	// G19: the tools the conversation has grown go last, so the list only ever grows at its end.
	return append(list, a.chemotionGrownDefs()...)
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

// attach makes a file or folder readable from now on (a.mu held).
func (a *Agent) attach(path string) {
	for _, root := range a.sandbox.Roots {
		if root == path {
			return
		}
	}
	a.sandbox.AddRoot(path)
	a.attachments = append(a.attachments, path)
}

// Restore continues a saved conversation (history): its messages after the
// current system prompt, and the attachments that still exist.
func (a *Agent) Restore(messages []Message, roots []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.messages = a.messages[:1:1]
	for _, m := range messages {
		if m != nil && m["role"] != "system" {
			a.messages = append(a.messages, m)
		}
	}
	for _, item := range roots {
		if _, err := os.Stat(item); err == nil {
			a.attach(resolvePath(item))
		}
	}
	a.closeOpenCalls()
	// New subagents continue the numbering of the restored ones.
	a.subCount = 0
	a.subIDs = map[string]bool{}
	for _, m := range a.messages {
		for _, call := range toolCallsOf(m) {
			if pyStr(asMap(call["function"])["name"]) == tools.DelegateToolName {
				a.subCount++
				// the restored subagents' IDs: their call ids (the first one) or "<id>-<n>" (unknown here,
				// so a repeated call id always gets the suffix)
				if id := pyStr(call["id"]); id != "" {
					a.subIDs[id] = true
				}
			}
		}
	}
}

// ToMessages converts decoded JSON (history.Load's messages) into messages.
func ToMessages(v any) []Message {
	switch x := v.(type) {
	case []Message:
		return x
	case []any:
		out := make([]Message, 0, len(x))
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// Cancel ends the running turn: the HTTP stream is closed and a waiting
// Execute returns. Safe from any goroutine; a turn that has not started is
// not affected (Send/Retry clear it).
func (a *Agent) Cancel() {
	a.cancelMu.Lock()
	defer a.cancelMu.Unlock()
	a.cancelled.Store(true)
	if a.cancelFn != nil {
		a.cancelFn()
	}
}

// Cancelled reports whether Cancel was called since the turn began.
func (a *Agent) Cancelled() bool { return a.cancelled.Load() }

// begin clears the cancel state and makes the turn's context.
func (a *Agent) begin() context.Context {
	a.cancelMu.Lock()
	defer a.cancelMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelFn = cancel
	a.cancelled.Store(false)
	return ctx
}

// Send adds the user's message (with the attachments' note) and runs the turn
// in the caller's goroutine. attachments are files and folders the user attached.
func (a *Agent) Send(text string, attachments []string) { a.send(text, attachments, false) }

// SendMCPAdmin is Send for a message that started with "/mcp" (tools.MCPCommand):
// the MCP admin tools are offered in this turn.
func (a *Agent) SendMCPAdmin(text string, attachments []string) { a.send(text, attachments, true) }

func (a *Agent) send(text string, attachments []string, mcpAdmin bool) {
	ctx := a.begin()
	a.mu.Lock()
	a.busy = true
	a.failedRun = false
	a.mcpAdmin = mcpAdmin
	var lines []string
	for _, item := range attachments {
		path := resolvePath(item)
		if _, err := os.Stat(path); err == nil {
			a.attach(path)
			lines = append(lines, tools.DescribeAttachment(path))
		}
	}
	if len(lines) > 0 {
		text += tools.AttachmentNote + strings.Join(lines, "\n")
	}
	a.messages = append(a.messages, Message{"role": "user", "content": text})
	a.mu.Unlock()
	a.run(ctx)
}

// Retry repeats the request after an error: the messages end with the user's
// message or with tool results, which still wait for an answer.
func (a *Agent) Retry() {
	ctx := a.begin()
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	a.run(ctx)
}

func (a *Agent) startMCP(ctx context.Context) {
	hub := a.opts.MCP
	if hub == nil || !hub.Waiting() {
		return
	}
	a.emit("status", "Starting the MCP servers…")
	for _, problem := range hub.Start(ctx) {
		a.emit("warning", problem)
	}
}

func (a *Agent) maxRounds() int {
	if a.opts.MaxRounds > 0 {
		return a.opts.MaxRounds
	}
	return tools.MaxRounds
}

func (a *Agent) run(ctx context.Context) {
	defer func() {
		a.cancelMu.Lock()
		if a.cancelFn != nil {
			a.cancelFn()
		}
		a.cancelMu.Unlock()
		a.mu.Lock()
		a.pending = nil // a cancelled round's images go nowhere
		a.busy = false
		a.mu.Unlock()
	}()
	defer func() {
		// A bug must not leave the panel waiting forever.
		if r := recover(); r != nil {
			a.mu.Lock()
			a.closeOpenCalls()
			a.mu.Unlock()
			a.emit("error", fmt.Sprintf("panic: %v", r))
		}
	}()

	if a.opts.Subagent == nil { // a child shares the parent's hub, which the parent started
		a.startMCP(ctx)
	}
	for round := 0; round < a.maxRounds(); round++ {
		message, err := a.complete(ctx)
		if err != nil && !IsStopped(err) {
			a.mu.Lock()
			a.closeOpenCalls()
			a.mu.Unlock()
			if a.Cancelled() || ctx.Err() != nil {
				a.emit("stopped", nil)
			} else {
				a.emit("error", err.Error())
			}
			return
		}
		if err != nil || a.Cancelled() {
			break
		}
		calls := toolCallsOf(message)
		if len(calls) == 0 {
			a.emit("done", nil)
			return
		}
		a.runCalls(ctx, calls)
		if a.Cancelled() {
			break
		}
		a.addImages()
		if round == a.maxRounds()-1 {
			a.mu.Lock()
			a.messages = append(a.messages, Message{"role": "user", "content": tools.StoppedNote})
			a.mu.Unlock()
			a.emit("error", fmt.Sprintf("Stopped after %d tool rounds. Send a message to continue.", a.maxRounds()))
			return
		}
	}
	a.mu.Lock()
	a.closeOpenCalls()
	a.mu.Unlock()
	a.emit("stopped", nil)
}

// toolCallsOf are a message's tool calls, whether live ([]Message) or loaded
// from the history ([]any).
func toolCallsOf(message Message) []Message {
	switch calls := message["tool_calls"].(type) {
	case []Message:
		return calls
	case []any:
		out := make([]Message, 0, len(calls))
		for _, c := range calls {
			if m, ok := c.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// addImages appends view_page's images of this round as one user message
// after the tool answers (a message between them would break the tool calls).
func (a *Agent) addImages() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if message := ImagesMessage(a.pending); message != nil {
		a.messages = append(a.messages, message)
	}
	a.pending = nil
}

// closeOpenCalls answers every tool call without an answer, or the next
// request is refused (a.mu held).
func (a *Agent) closeOpenCalls() {
	answered := map[string]bool{}
	for _, message := range a.messages {
		if message["role"] == "tool" {
			answered[pyStr(message["tool_call_id"])] = true
		}
	}
	for _, message := range append([]Message(nil), a.messages...) {
		for _, call := range toolCallsOf(message) {
			id := pyStr(call["id"])
			if !answered[id] {
				a.messages = append(a.messages, Message{"role": "tool", "tool_call_id": call["id"],
					"content": "Not run: the user stopped the assistant."})
			}
		}
	}
}

// imagesRefused: the server refused the request because the model takes no
// images: drop them, switch view_page off for this conversation and say so.
func (a *Agent) imagesRefused(err error) bool {
	refused := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !ImagesRefused(err, a.messages) {
			return false
		}
		a.messages = WithoutImages(a.messages, NoImagesWhy)
		off := false
		a.setVision(&off)
		return true
	}()
	if !refused {
		return false
	}
	a.emit("warning", "This model cannot see images; view_page is off for this conversation.")
	return true
}

func (a *Agent) request() Request {
	msgs := RequestMessages(a.messages)
	if a.opts.HistoryTurns > 0 { // G19: only the request is cut, a.messages stay complete
		msgs = CutOldToolResults(msgs, a.opts.HistoryTurns, CutKeepChars)
	}
	return Request{Model: a.model, Messages: msgs, Tools: a.currentTools(), ExtraBody: a.opts.ExtraBody}
}

// complete is one streamed chat completion; it appends the assistant message
// to the history (also a partial one when a cancel ended the stream).
func (a *Agent) complete(ctx context.Context) (Message, error) {
	// The locked parts run in closures with a deferred unlock: a panic in them
	// (e.g. in the MCP hub's OpenAITools) must release a.mu, or run's recover
	// handler would block on it forever.
	req := func() Request {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.dropReasoning {
			a.dropReasoning = false
			for _, message := range a.messages {
				delete(message, "reasoning_content")
			}
		}
		PruneImages(a.messages, a.vision)
		return a.request()
	}()

	result, err := a.client.Complete(ctx, req, a.emit)
	if err != nil && !IsStopped(err) && a.imagesRefused(err) {
		req = func() Request {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.request()
		}()
		result, err = a.client.Complete(ctx, req, a.emit)
	}
	if result != nil {
		func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.usage = append(a.usage, result.Entry)
			if result.Keep() {
				a.normalizeToolNames(result.Message)
				a.messages = append(a.messages, result.Message)
			}
		}()
		if a.onUsage != nil {
			a.onUsage(result.Entry)
		}
	}
	if result == nil {
		return nil, err
	}
	return result.Message, err
}

// decodeArguments parses a call's arguments (numbers as json.Number).
func decodeArguments(raw string) (map[string]any, error) {
	if raw == "" {
		raw = "{}"
	}
	value, err := decodeValue(raw)
	if err != nil {
		return nil, err
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not an object")
	}
	return obj, nil
}

func decodeValue(raw string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("extra data")
	}
	return v, nil
}

// runCalls runs one assistant message's tool calls: the delegate_task calls concurrently (the subagent
// semaphore limits them), the others one after the other as before. The answers are appended in the
// order of the calls. Without delegate_task calls each answer is appended as soon as it exists.
func (a *Agent) runCalls(ctx context.Context, calls []Message) {
	delegates := make([]bool, len(calls))
	hasDelegate := false
	for i, call := range calls {
		delegates[i] = a.isDelegate(call)
		hasDelegate = hasDelegate || delegates[i]
	}
	if !hasDelegate {
		for _, call := range calls {
			if a.Cancelled() {
				break
			}
			a.appendResult(call, a.toolResult(ctx, call))
		}
		return
	}
	results := make([]string, len(calls))
	done := make([]bool, len(calls))
	// Numbers are given in the calls' order, before anything runs.
	indexes := make([]int, len(calls))
	a.mu.Lock()
	for i := range calls {
		if delegates[i] {
			a.subCount++
			indexes[i] = a.subCount
		}
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for i, call := range calls {
		if !delegates[i] {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = a.toolResultIndexed(ctx, call, indexes[i])
			done[i] = true
		}()
	}
	for i, call := range calls {
		if delegates[i] || a.Cancelled() {
			continue
		}
		results[i] = a.toolResult(ctx, call)
		done[i] = true
	}
	wg.Wait() // a child never outlives the turn
	for i, call := range calls {
		if done[i] {
			a.appendResult(call, results[i])
		}
	}
}

func (a *Agent) appendResult(call Message, result string) {
	a.mu.Lock()
	a.messages = append(a.messages, Message{"role": "tool", "tool_call_id": call["id"], "content": result})
	a.mu.Unlock()
}

// toolResult is the answer text of one call.
func (a *Agent) toolResult(ctx context.Context, call Message) string {
	return a.toolResultIndexed(ctx, call, 0)
}

// toolResultIndexed: index is the subagent number of a delegate_task call (given by runCalls).
func (a *Agent) toolResultIndexed(ctx context.Context, call Message, index int) string {
	function := asMap(call["function"])
	name := pyStr(function["name"])
	rawArguments := pyStr(function["arguments"])
	if name == InvalidToolName {
		a.mu.Lock()
		original, known := a.invalidNames[pyStr(call["id"])]
		a.mu.Unlock()
		if known {
			return a.unknownToolAnswer(original, true)
		}
	}
	arguments, err := decodeArguments(rawArguments)
	if err != nil {
		return fmt.Sprintf("Invalid JSON arguments (%s); call %s again with a JSON object.", err, name)
	}
	callID := ""
	if truthy(call["id"]) {
		callID = pyStr(call["id"])
	}
	if index > 0 { // delegate_task: runs beside other calls, CurrentCallID stays empty
		return a.delegate(ctx, callID, index, arguments)
	}
	// Every executor call carries its call id and subagent (CallFrom).
	ctx = WithCall(ctx, callID, a.opts.Subagent)
	a.mu.Lock()
	a.callID = callID
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.callID = ""
		a.mu.Unlock()
	}()
	return a.dispatch(ctx, name, arguments, rawArguments)
}

// argString is str(arguments.get(key) or "").
func argString(arguments map[string]any, key string) string {
	if v := arguments[key]; truthy(v) {
		return pyStr(v)
	}
	return ""
}

func (a *Agent) execute(ctx context.Context, purpose, code, target, tool string) string {
	if a.opts.Execute == nil {
		return "Error: no executor is configured."
	}
	return a.opts.Execute.Execute(ctx, purpose, code, target, tool)
}

func (a *Agent) dispatch(ctx context.Context, name string, arguments map[string]any, raw string) string {
	hub := a.opts.MCP
	a.mu.Lock()
	vision := a.vision
	mcpAdmin := a.mcpAdmin
	a.mu.Unlock()
	if raw == "" {
		raw = "{}"
	}

	target := ""
	switch {
	case name == "execute_python":
		target = "chemotion"
	case a.jupyter && name == "execute_jupyter":
		target = "jupyter"
	case a.jupyter && name == "start_jupyter_job":
		target = "job"
	}
	if target != "" {
		code := argString(arguments, "code")
		if strings.TrimSpace(code) == "" {
			return "No code given."
		}
		callID, _ := CallFrom(ctx)
		if target == "chemotion" && a.findFirstGate(callID) {
			return FindFirstAnswer
		}
		answer := a.execute(ctx, argString(arguments, "purpose"), code, target, "")
		return a.noteRun(answer)
	}
	if answer, ok := a.dispatchChemotion(ctx, name, arguments, raw); ok {
		return answer
	}
	if hub != nil && strings.HasPrefix(name, tools.MCPToolPrefix) && hub.Has(name) {
		return a.execute(ctx, tools.ToolSummary(name, arguments), tools.IndentJSON(raw), "mcp", name)
	}
	if hub != nil && mcpAdmin && tools.IsMCPAdminTool(name) {
		switch name {
		case "list_mcp_servers":
			a.emit("tool", tools.ToolSummary(name, arguments))
			return hub.Describe()
		case "add_mcp_server":
			return a.execute(ctx, tools.ToolSummary(name, arguments), tools.MCPServerEntryJSON(raw), "mcp-add", "")
		}
		return a.execute(ctx, tools.ToolSummary(name, arguments),
			pyDumps(map[string]any{"name": argString(arguments, "name")}), "mcp-remove", "")
	}
	if name == "jupyter_jobs" && a.jupyter && a.opts.Jobs != nil {
		text := a.opts.Jobs()
		a.emit("tool", tools.ToolSummary(name, arguments))
		return text
	}
	if name == "save_lesson" && !a.opts.Headless && a.opts.Lessons != nil {
		text := a.opts.Lessons(arguments)
		if strings.HasPrefix(text, "Lesson ") { // saved or removed; refusals stay out of the chat
			a.emit("tool", tools.ToolSummary(name, arguments))
		}
		return text
	}
	if name == "report_api_bug" && a.opts.Developer && a.opts.ReportAPIBug != nil {
		a.emit("tool", tools.ToolSummary(name, arguments))
		return a.opts.ReportAPIBug(arguments, a.opts.ReportOrigin)
	}
	// Offered (BuildTools) but not wired by this program: say so, instead of
	// "there is no tool save_lesson" next to a list that names it.
	if (name == "save_lesson" && !a.opts.Headless) || (name == "report_api_bug" && a.opts.Developer) {
		return "Error: " + name + " is not available in this program."
	}
	switch {
	case name == "view_page" && (vision == nil || *vision):
		a.mu.Lock()
		full := len(a.pending) >= MaxInlineImages
		a.mu.Unlock()
		if full {
			return fmt.Sprintf("Not shown: at most %d images per step. Look at the others in the next step.", MaxInlineImages)
		}
		answer := a.sandbox.Call(name, arguments)
		if answer.Image == nil {
			return answer.Text
		}
		region := "full"
		if truthy(arguments["region"]) {
			region = pyStr(arguments["region"])
		}
		a.mu.Lock()
		a.pending = append(a.pending, PendingImage{DataURL: answer.Image.DataURL(), Path: answer.Path,
			Page: arguments["page"], Region: region})
		a.mu.Unlock()
		a.emit("image", map[string]any{"summary": tools.ToolSummary(name, arguments), "data": answer.Image.Data,
			"mime": answer.Image.Mime, "path": answer.Path})
		return answer.Text
	case name == "read_file" || name == "grep" || name == "list_files":
		answer := a.sandbox.Call(name, arguments)
		if !answer.Failed {
			a.emit("tool", tools.ToolSummary(name, arguments))
		}
		return answer.Text
	}
	return a.unknownToolAnswer(name, false)
}

// unknownToolAnswer is the answer to a tool that is not offered: the list of offered tools, plus a
// "did you mean" when one of them is close (G20). quote: the name is shown quoted (an invalid name).
func (a *Agent) unknownToolAnswer(name string, quote bool) string {
	var names []string
	func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, tool := range a.currentTools() {
			names = append(names, tools.ToolName(tool))
		}
	}()
	hint := ""
	if tools.IsMCPAdminTool(name) {
		hint = " MCP servers can only be added or removed in a turn whose message starts with /mcp; tell the user to write one."
	}
	shown := name
	if quote {
		shown = fmt.Sprintf("%q", name)
	}
	text := fmt.Sprintf("There is no tool %s. Use one of: %s.%s", shown, strings.Join(names, ", "), hint)
	if near := tools.DidYouMean(name, names); near != "" {
		text += fmt.Sprintf(" Did you mean `%s`?", near)
	}
	return text
}

// InvalidToolName replaces a streamed tool name that is empty or not a valid function name, so the next
// request stays valid (G20).
const InvalidToolName = "invalid_tool_name"

var validToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// normalizeToolNames trims the names of message's tool calls in place (a padded name made the next
// request fail with HTTP 400) and replaces an invalid one by InvalidToolName, remembering the
// original by call id. Called with a.mu held.
func (a *Agent) normalizeToolNames(message Message) {
	for _, call := range toolCallsOf(message) {
		function := asMap(call["function"])
		if function == nil {
			continue
		}
		name, ok := function["name"].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(name)
		if validToolName.MatchString(trimmed) {
			function["name"] = trimmed
			continue
		}
		if a.invalidNames == nil {
			a.invalidNames = map[string]string{}
		}
		a.invalidNames[pyStr(call["id"])] = name
		function["name"] = InvalidToolName
	}
}
