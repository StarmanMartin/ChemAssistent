package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// Card states (CSS classes of the card and the tab's dot).
const (
	StateWaiting = "waiting"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// Auto-run modes of a card (PendingRequest.auto).
const (
	AutoReadOnly = "readonly"
	AutoAlways   = "always"
)

// TargetInfo is what a card says per target (app.TARGETS).
type TargetInfo struct {
	Default    string // the purpose when the model gave none
	Tag        string // in the card's head
	RunLabel   string
	RunTooltip string
	Noun       string // what is being confirmed
}

// Targets are the cards' texts per target.
var Targets = map[string]TargetInfo{
	executor.TargetChemotion: {"Run code against Chemotion", "", "Run", "Run this code against Chemotion", "code"},
	executor.TargetJupyter:   {"Run code in JupyterLab", "JupyterLab", "Run", "Run this code in JupyterLab", "code"},
	executor.TargetJob: {"Start a background job in JupyterLab", "JupyterLab job", "Run",
		"Start this code as a background job in JupyterLab", "code"},
	executor.TargetMCP: {"Call an MCP tool", "MCP", "Call", "Call the tool with these arguments", "tool call"},
	executor.TargetMCPAdd: {"Add an MCP server", "MCP setup", "Add server",
		"Start this server, and save it in the settings if it works", "change"},
	executor.TargetMCPRemove: {"Remove an MCP server", "MCP setup", "Remove server",
		"Remove this server from the settings", "change"},
}

// TargetOf is the texts of a target (an unknown one is "chemotion").
func TargetOf(target string) TargetInfo {
	if t, ok := Targets[target]; ok {
		return t
	}
	return Targets[executor.TargetChemotion]
}

// ToolNames is the agent's function name per target (teaching data); "mcp" calls carry their own.
var ToolNames = map[string]string{
	executor.TargetChemotion: "execute_python", executor.TargetJupyter: "execute_jupyter",
	executor.TargetJob: "start_jupyter_job", executor.TargetMCPAdd: "add_mcp_server",
	executor.TargetMCPRemove: "remove_mcp_server",
}

func isMCPTarget(target string) bool {
	return target == executor.TargetMCP || target == executor.TargetMCPAdd || target == executor.TargetMCPRemove
}

// CardResult is what a run produced, for the result page below the card.
type CardResult struct {
	OK     bool
	Stdout string
	Error  string
	// Result is the `result` of a Chemotion snippet as JSON; nil when it failed or was not set.
	Result json.RawMessage
	// Value is the value of the last expression of a JupyterLab run (HasValue).
	Value    string
	HasValue bool
	// Images are the PNG figures of a JupyterLab run (base64).
	Images []string
	// ExchangedFiles are absolute paths of the run's files in the exchange folder.
	ExchangedFiles []string
	Notes          []string
	NotebookURL    string
	Job            string
	NewKernel      bool
}

// CardView is the state of one card as the UI shows it (a snapshot; every change sends a new one).
type CardView struct {
	Number     int
	Purpose    string // shown: the model's, else the target's default
	RawPurpose string // the model's purpose as it came ("" = none: the tab says "#n Code")
	Code       string // the model's code: where the editor starts
	Language   string // "python" or "json"
	Target     string
	Tool       string
	// G18: a chemotion_ tool call (execute_python whose code the catalog wrote). ChemotionTool is the
	// name without prefix (Tool keeps the prefixed one), Effect read/write/destructive, Arguments the
	// call's JSON arguments.
	ChemotionTool string
	Effect        string
	Arguments     string
	Tag           string // in the head, right ("JupyterLab", "MCP · server")
	Time          string // "15:04:05"
	Auto          string // "", AutoReadOnly, AutoAlways
	AutoBadge     string // "auto · read-only" / "auto-run" / ""
	AutoReason    string // why auto-run was skipped ("" = not skipped)
	Subagent      string // G14: the subagent's ID (its block holds the card); "" = the main agent
	RunLabel      string
	RunTooltip    string
	Noun          string
	State         string
	Status        string
	// Editable: the code may be edited (waiting, not auto). Actions: Run/Reject are shown.
	Editable bool
	Actions  bool
	// Running: spinner and Cancel button.
	Running bool
	Result  *CardResult
}

type reply struct {
	ok   bool
	text string
}

// Card is one execute_* call waiting for the user (or running by itself). The UI calls Run, Reject and
// Cancel; the agent's goroutine waits for the outcome. Safe for concurrent use.
type Card struct {
	conv   *Conversation
	number int
	req    executor.Request // the model's: Purpose, Code, Target, Tool
	when   time.Time
	auto   string
	reason string
	event  *training.Event
	chem   *agent.ChemotionCall // G18: the chemotion_ tool call behind the code (nil = plain code)

	mu      sync.Mutex
	state   string
	status  string
	running bool
	result  *CardResult
	cancel  context.CancelFunc
	reply   *reply
	done    chan struct{} // closed with the reply, or when the agent stopped waiting
	links   []Link

	// What the notebook records (records.go).
	callID    string // the agent's tool call id ("" for a CLI agent)
	subagent  string // G14: the ID of the subagent that asked ("" = the main agent)
	turn      int    // user messages so far
	ran       string // the code that ran ("" = it did not)
	decision  string // run, edited, auto, rejected
	duration  *float64
	ok        *bool
	abandoned bool // the agent stopped waiting before the card ran
}

func (c *Card) head() string { return fmt.Sprintf("#%d %s", c.number, c.req.Purpose) }

// Number is the card's number (1, 2, ... per conversation).
func (c *Card) Number() int { return c.number }

// View is the card's current state.
func (c *Card) View() CardView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.view()
}

func (c *Card) view() CardView {
	info := TargetOf(c.req.Target)
	purpose := c.req.Purpose
	if purpose == "" {
		purpose = info.Default
	}
	tag := info.Tag
	if c.req.Target == executor.TargetMCP {
		tag = "MCP · " + splitToolServer(c.req.Tool)
	}
	chemTool, effect, arguments := "", "", ""
	if c.chem != nil {
		chemTool, effect, arguments = ChemotionLabel(*c.chem), c.chem.Effect, c.chem.Raw
		tag = ChemotionTag(chemTool)
	}
	language := "python"
	if isMCPTarget(c.req.Target) {
		language = "json"
	}
	badge := ""
	switch c.auto {
	case AutoReadOnly:
		badge = "auto · read-only"
	case AutoAlways:
		badge = "auto-run"
	}
	return CardView{Number: c.number, Purpose: purpose, RawPurpose: c.req.Purpose, Code: c.req.Code, Language: language, Target: c.req.Target,
		Tool: c.req.Tool, ChemotionTool: chemTool, Effect: effect, Arguments: arguments, Tag: tag, Time: c.when.Format("15:04:05"), Auto: c.auto, AutoBadge: badge, AutoReason: c.reason,
		Subagent: c.subagent, RunLabel: info.RunLabel, RunTooltip: info.RunTooltip, Noun: info.Noun, State: c.state, Status: c.status,
		Editable: c.state == StateWaiting && c.auto == "", Actions: c.state == StateWaiting && c.auto == "",
		Running: c.running, Result: c.result}
}

// ChemotionLabel is what a chemotion_ call is called for the user: the delegated operation of
// run_read_operation/run_write_operation (G19), else the tool's name (without prefix).
func ChemotionLabel(call agent.ChemotionCall) string {
	if call.Operation != "" {
		return call.Operation
	}
	return call.Name
}

// ChemotionTag is the card header's tag of a chemotion_ tool call.
func ChemotionTag(tool string) string { return "chemotion · " + tool }

// splitToolServer is the server of an agent's MCP tool name mcp__<server>__<tool>.
func splitToolServer(name string) string {
	rest := strings.TrimPrefix(name, "mcp__")
	server, _, _ := strings.Cut(rest, "__")
	return server
}

func (c *Card) waitingStatus() string {
	info := TargetOf(c.req.Target)
	switch {
	case c.auto != "":
		return fmt.Sprintf("Auto-run: this %s runs without your confirmation.", info.Noun)
	case c.reason != "":
		return fmt.Sprintf("Waiting for your confirmation (auto-run skipped: %s). Nothing runs before you click %s.",
			c.reason, info.RunLabel)
	}
	return fmt.Sprintf("Waiting for your confirmation. Nothing runs before you click %s.", info.RunLabel)
}

// setState changes state and status and tells the UI (c.mu held on entry, released before sending).
func (c *Card) setState(state, status string) CardView {
	c.state, c.status = state, status
	return c.view()
}

// Reject says no (RequestCard.reject): the agent hears the reason. Only while the card waits.
func (c *Card) Reject(reason string) {
	reason = strings.TrimFunc(reason, pyIsSpace)
	c.mu.Lock()
	if c.state != StateWaiting {
		c.mu.Unlock()
		return
	}
	if c.event != nil {
		c.conv.decide(c.event, training.Decision{Decision: "rejected", RejectReason: reason})
	}
	status := "Rejected"
	if reason != "" {
		status += ": " + reason
	}
	c.decision = "rejected"
	view := c.setState(StateFailed, status+". The "+TargetOf(c.req.Target).Noun+" did not run.")
	c.mu.Unlock()
	c.conv.recordCard(c)
	c.conv.emit(CardChanged{view})
	c.answer(false, executor.RejectedText(c.req.Target, reason))
}

// Run runs code (the editor's content; the model's code when unchanged). Only while the card waits;
// empty code does nothing (RequestCard.run).
func (c *Card) Run(code string) {
	if strings.TrimFunc(code, pyIsSpace) == "" {
		return
	}
	c.start(code)
}

func (c *Card) start(code string) {
	c.mu.Lock()
	if c.state != StateWaiting {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.running = cancel, true
	view := c.setState(StateRunning, "Running…")
	c.mu.Unlock()
	c.conv.emit(CardChanged{view})
	started := time.Now()
	go func() {
		defer cancel()
		req := c.req
		if code != c.req.Code {
			req.OriginalCode, req.Code = c.req.Code, code
		}
		result := c.conv.run(ctx, req)
		c.finish(code, req, result, time.Since(started))
	}()
}

// Cancel stops a running execution (the card's Cancel button); the run answers as failed.
func (c *Card) Cancel() {
	c.mu.Lock()
	cancel := c.cancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Card) finish(code string, req executor.Request, res executor.Result, elapsed time.Duration) {
	cardResult := c.conv.cardResult(c.req.Target, res)
	c.mu.Lock()
	c.running = false
	c.result = cardResult
	decision := "run"
	switch {
	case c.auto != "":
		decision = "auto"
	case code != c.req.Code:
		decision = "edited"
	}
	okValue, durationValue := res.OK, roundMilli(elapsed.Seconds())
	c.ran, c.decision, c.ok, c.duration = code, decision, &okValue, &durationValue
	if c.event != nil {
		ok := res.OK
		duration := roundMilli(elapsed.Seconds())
		errText := res.Error
		if r := []rune(errText); len(r) > 500 {
			errText = string(r[:500])
		}
		c.conv.decide(c.event, training.Decision{Decision: decision, ExecutedCode: code, OK: &ok, Error: errText,
			DurationS: &duration, AutoMode: c.auto})
	}
	abandoned := isClosed(c.done) && c.reply == nil
	note := ""
	if abandoned {
		note = " The assistant had stopped waiting, so it did not get this output."
	}
	var view CardView
	switch {
	case res.OK && res.Job != "":
		view = c.setState(StateDone, fmt.Sprintf("Started background job %s; it runs in JupyterLab.%s", res.Job, note))
	case res.OK:
		view = c.setState(StateDone, fmt.Sprintf("Ran in %.1f s.%s", elapsed.Seconds(), note))
	default:
		view = c.setState(StateFailed, fmt.Sprintf("Failed after %.1f s.%s", elapsed.Seconds(), note))
	}
	links := c.conv.collectLinks(c.head(), c.req.Target, cardResult, res)
	c.links = links
	c.mu.Unlock()
	c.conv.recordCard(c)
	c.conv.emit(CardChanged{view})
	for _, link := range links {
		c.conv.addLink(link)
	}
	c.answer(res.OK, executor.AnswerText(req, res))
}

func roundMilli(seconds float64) float64 {
	return float64(int64(seconds*1000+0.5)) / 1000
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// answer is PendingRequest.answer: the first answer wins.
func (c *Card) answer(ok bool, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reply == nil && !isClosed(c.done) {
		c.reply = &reply{ok, text}
		close(c.done)
	}
}

// abandon is PendingRequest.abandoned plus RequestCard._on_abandoned: the agent stopped waiting. A
// waiting card fails; a running auto card is cancelled; a manual run (the user clicked Run) goes on.
func (c *Card) abandon() {
	c.mu.Lock()
	if !isClosed(c.done) {
		close(c.done)
	}
	var view CardView
	changed := false
	switch {
	case c.state == StateWaiting && c.conv.closed.Load():
		// The conversation is closing: Close rejects the card ("The user closed the conversation.").
	case c.state == StateWaiting:
		c.abandoned, c.decision = true, "abandoned"
		view, changed = c.setState(StateFailed, "Not run: the assistant was stopped."), true
	case c.state == StateRunning && c.auto != "":
		if c.cancel != nil {
			c.cancel()
		}
	}
	c.mu.Unlock()
	if changed {
		c.conv.recordCard(c)
		c.conv.emit(CardChanged{view})
	}
}

// Close: the conversation ends. A waiting card is rejected ("The user closed the conversation."), a
// running one cancelled.
func (c *Card) Close() {
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	if state == StateWaiting {
		c.Reject("The user closed the conversation.")
	} else {
		c.Cancel()
	}
}

// Finished says whether the card is done or failed (may be pruned).
func (c *Card) Finished() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state != StateWaiting && c.state != StateRunning
}

// --- auto-run ---------------------------------------------------------------------------

// DestructiveReason is why a destructive chemotion_ tool call is not run automatically (T44).
const DestructiveReason = "deletions and transfers are always confirmed"

// WriteReason is why a chemotion_ tool that changes data is not run automatically in read-only mode.
const WriteReason = "this Chemotion tool changes data"

// ReadOnlyFunc says whether code only reads (executor.Checker); an error means "not read-only".
type ReadOnlyFunc func(ctx context.Context, code string) (bool, string, error)

// DecideAuto is the auto-run decision of AssistantWindow._show_request for the conversation's current
// mode: auto is AutoReadOnly, AutoAlways or "" (wait for Run/Reject); reason says why auto-run was
// skipped (shown on the card). mcpReadOnly is the MCP tool's readOnlyHint.
func DecideAuto(ctx context.Context, mode, target, code string, mcpReadOnly bool, readOnly ReadOnlyFunc) (auto, reason string) {
	effect, guessed := "", false
	if call, ok := agent.ChemotionCallFrom(ctx); ok && target == executor.TargetChemotion {
		effect, guessed = call.Effect, call.Guessed
	}
	switch {
	case effect == chemmcp.EffectDestructive:
		// T44: deletions and transfers are confirmed in every mode.
		if mode != "off" {
			reason = DestructiveReason
		}
	case effect == chemmcp.EffectWrite && mode == "readonly":
		// The catalog says the tool changes data: the read-only heuristic must not overrule it.
		reason = WriteReason
	case effect == chemmcp.EffectRead && mode == "readonly" && !guessed:
		// D1 (G20): the catalog's "read" is trusted; the heuristic is not asked. A guessed "read"
		// (run_read_operation of an operation the catalog does not list) goes to the heuristic below.
		auto = AutoReadOnly
	case target == executor.TargetMCPAdd || target == executor.TargetMCPRemove:
		if mode != "off" {
			reason = "MCP servers are only added or removed with your confirmation"
		}
	case target == executor.TargetMCP && mode == "readonly":
		if mcpReadOnly {
			auto = AutoReadOnly
		} else {
			reason = "the MCP server does not mark this tool read-only"
		}
	case mode == "always":
		auto = AutoAlways
	case mode == "readonly" && target != executor.TargetChemotion:
		reason = "JupyterLab code is never checked for read-only"
	case mode == "readonly":
		if readOnly == nil {
			return "", "the read-only check is not available"
		}
		ok, why, err := readOnly(ctx, code)
		switch {
		case err != nil:
			reason = "the read-only check failed: " + err.Error()
		case ok:
			auto = AutoReadOnly
		default:
			reason = why
		}
	}
	return auto, reason
}

// --- links ------------------------------------------------------------------------------

// ResultLinks are (text, url) of every element in a result: the objects with a "url" (result_links).
func ResultLinks(raw json.RawMessage) []Link {
	var found []Link
	walkLinks(raw, &found)
	return found
}

type pair struct {
	key   string
	value json.RawMessage
}

func objectPairs(raw json.RawMessage) ([]pair, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if d, ok := token.(json.Delim); err != nil || !ok || d != '{' {
		return nil, false
	}
	var pairs []pair
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		pairs = append(pairs, pair{key, value})
	}
	return pairs, true
}

func walkLinks(raw json.RawMessage, found *[]Link) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return
	}
	switch raw[0] {
	case '{':
		pairs, ok := objectPairs(raw)
		if !ok {
			return
		}
		get := func(key string) json.RawMessage {
			for i := len(pairs) - 1; i >= 0; i-- { // the last duplicate wins, like a dict
				if pairs[i].key == key {
					return pairs[i].value
				}
			}
			return nil
		}
		var target string
		if json.Unmarshal(get("url"), &target) == nil && target != "" {
			var parts []string
			for _, key := range []string{"short_label", "name", "label", "element_type"} {
				text := scalarText(get(key))
				if text != "" && !contains(parts, text) {
					parts = append(parts, text)
				}
			}
			text := strings.Join(parts, " · ")
			if text == "" {
				text = target
			}
			*found = append(*found, Link{Section: "Chemotion", Text: text, URL: target})
		}
		seen := map[string]bool{}
		for _, p := range pairs { // dict order, duplicates once with their last value
			if seen[p.key] {
				continue
			}
			seen[p.key] = true
			if v := get(p.key); len(v) > 0 && (v[0] == '{' || v[0] == '[') {
				walkLinks(v, found)
			}
		}
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) == nil {
			for _, item := range items {
				walkLinks(item, found)
			}
		}
	}
}

// scalarText is str(value or "") of a JSON scalar.
func scalarText(raw json.RawMessage) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return ""
	case float64:
		if x == 0 {
			return ""
		}
		return strings.TrimSuffix(fmt.Sprintf("%v", x), ".0")
	}
	return ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// FileURI is Path.as_uri().
func FileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
