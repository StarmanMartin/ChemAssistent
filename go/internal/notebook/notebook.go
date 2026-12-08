// Package notebook is a conversation as a Jupyter notebook (G10, owner decision T27): nbformat 4.5
// with the user's messages and the answers as markdown cells, every snippet that was run (or
// rejected) as a code cell with its outputs, and the agent's raw messages in the notebook's metadata
// (metadata.chemassistent.messages), from which the app restores the conversation exactly. The cells
// are what JupyterLab shows; on reading, only the metadata and the code cells' records count (the
// markdown cells of the messages are derived and ignored). No credentials ever reach this package:
// it sees code, outputs and messages only (T29).
//
// The package imports no GTK and nothing of the app; history stores the files, app builds the Doc.
package notebook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// MaxFigureBytes is the largest figure (decoded PNG) a notebook keeps; a larger one stays in the
// exchange folder and the cell says so.
const MaxFigureBytes = 2 << 20

// FormatVersion is metadata.chemassistent.format.
const FormatVersion = 1

// Card states of a recorded card.
const (
	StateDone      = "done"
	StateFailed    = "failed"
	StateRejected  = "rejected"
	StateAbandoned = "abandoned"
)

// Roles of metadata.chemassistent.role of a cell.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleNote      = "note"
	RoleCode      = "code"
	// G14: the cells around a subagent's cards (ignored on reading; the records hold the data).
	RoleSubagent       = "subagent"
	RoleSubagentAnswer = "subagent-answer"
)

// Subagent states of a SubagentRecord.
const (
	SubagentDone    = "done"
	SubagentFailed  = "failed"
	SubagentStopped = "stopped"
)

// Targets (executor's names; this package does not import it).
const (
	targetChemotion = "chemotion"
	targetJupyter   = "jupyter"
	targetJob       = "job"
)

// Card is the record of one execute_* call: what ran, how it was decided, what came out. The fields
// without a json name are the code cell's source and outputs, the rest its metadata.
type Card struct {
	CallID     string `json:"call_id,omitempty"` // the agent's tool call id; "" for a CLI agent's card
	Turn       int    `json:"turn,omitempty"`    // user messages so far (places a card without a call id)
	Number     int    `json:"number"`
	Purpose    string `json:"purpose"`     // as shown (the target's default when the model gave none)
	RawPurpose string `json:"raw_purpose"` // as the model gave it
	Tool       string `json:"tool,omitempty"`
	// ChemotionTool (G18): the chemotion_ tool call whose rendered code this cell holds (metadata key
	// "chemotion_tool"; optional, format still 1; "tool" is the prefixed name or the MCP tool).
	ChemotionTool *ChemotionToolRecord `json:"chemotion_tool,omitempty"`
	Target        string               `json:"target"`
	Tag           string               `json:"tag,omitempty"`
	Language      string               `json:"language,omitempty"` // "python" or "json"
	Time          string               `json:"time,omitempty"`
	Auto          string               `json:"auto,omitempty"`
	AutoReason    string               `json:"auto_reason,omitempty"`
	State         string               `json:"state"`
	Status        string               `json:"status,omitempty"`
	Decision      string               `json:"decision,omitempty"` // run, edited, rejected, auto, abandoned
	OriginalCode  string               `json:"original_code,omitempty"`
	DurationS     *float64             `json:"duration_s,omitempty"`
	OK            *bool                `json:"ok,omitempty"`
	Notes         []string             `json:"notes,omitempty"`
	NotebookURL   string               `json:"notebook_url,omitempty"`
	Job           string               `json:"job,omitempty"`
	NewKernel     bool                 `json:"new_kernel,omitempty"`
	Files         []string             `json:"files,omitempty"`    // the run's exchanged files, relative to the exchange folder
	Subagent      string               `json:"subagent,omitempty"` // G14: the ID of the subagent (the parent's delegate_task call id) that ran it; "" = the main agent
	// Omitted are texts for figures that were too large to store (MaxFigureBytes), shown as outputs.
	Omitted []string `json:"-"` // (kept as text outputs)
	// Synthesized: made from the agent's messages (migration), not recorded by the app.
	Synthesized bool `json:"synthesized,omitempty"`

	Code     string          `json:"-"` // the code that ran (the cell's source)
	Stdout   string          `json:"-"`
	Error    string          `json:"-"`
	Result   json.RawMessage `json:"-"` // the `result` of a Chemotion snippet
	Value    string          `json:"-"` // the value of the last expression of a JupyterLab run
	HasValue bool            `json:"-"`
	Images   []string        `json:"-"` // PNG figures (base64)
}

// ChemotionToolRecord is a chemotion_ tool call: name without prefix, the decoded arguments, the effect.
type ChemotionToolRecord struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Effect    string         `json:"effect,omitempty"`
}

// Note is a line of the chat that is no message (a model switch): shown after `After` messages.
type Note struct {
	After int    `json:"after"`
	Text  string `json:"text"`
	Icon  string `json:"icon,omitempty"`
	CSS   string `json:"css,omitempty"`
}

// SubagentRecord is one finished subagent (G14, T38): ID is the parent's delegate_task call id, Index its
// number, State done, failed or stopped, Answer its final text, Error the error text, Messages its own
// messages without the system prompt (raw, as the agent wrote them) and Usage its chat completions.
type SubagentRecord struct {
	ID       string            `json:"id"`
	CallID   string            `json:"call_id,omitempty"` // the delegate_task call id ("" = ID, before G14's review)
	Index    int               `json:"index"`
	Task     string            `json:"task"`
	State    string            `json:"state"`
	Answer   string            `json:"answer,omitempty"`
	Error    string            `json:"error,omitempty"`
	Messages []json.RawMessage `json:"messages,omitempty"`
	Usage    []map[string]any  `json:"usage,omitempty"`
}

// Call is the record's delegate_task call id.
func (r SubagentRecord) Call() string {
	if r.CallID != "" {
		return r.CallID
	}
	return r.ID
}

// SubagentQueues are the records per delegate_task call id, in Index order (a repeated call id takes its
// records one after the other, like cards); a repeated or empty ID is left out.
func SubagentQueues(subs []SubagentRecord) map[string][]int {
	order := make([]int, 0, len(subs))
	seen := map[string]bool{}
	for i, r := range subs {
		if r.ID == "" || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		order = append(order, i)
	}
	sort.SliceStable(order, func(x, y int) bool { return subs[order[x]].Index < subs[order[y]].Index })
	queues := map[string][]int{}
	for _, i := range order {
		queues[subs[i].Call()] = append(queues[subs[i].Call()], i)
	}
	return queues
}

// Doc is one conversation.
type Doc struct {
	ID      string
	Title   string
	Model   string
	Agent   string
	Session string
	Created float64
	Updated float64
	Roots   []string
	// Messages are the agent's messages without the system prompt, as the agent wrote them.
	Messages []json.RawMessage
	Cards    []Card
	Notes    []Note
	// Subagents are the records of the subagents of this conversation (G14); their cards are in Cards
	// with Card.Subagent set.
	Subagents []SubagentRecord
	// Usage is the token usage of the conversation so far (agent.UsageTotal keys; nil = unknown).
	Usage map[string]any
	// Setup (G15): the values of the setup cell at the top; nil = no setup cell.
	Setup *Setup
	// Legacy: converted from an old JSON conversation (not stored). Only such a doc gets cards made
	// from its messages (Complete); the app records every card it shows, so an execute_* call without
	// a record in a doc it wrote never had a card (no JupyterLab, stopped before it ran).
	Legacy bool
}

// ErrNotNotebook: the file is no ChemAssistent conversation notebook.
var ErrNotNotebook = errors.New("not a ChemAssistent conversation notebook")

// --- the file's JSON ------------------------------------------------------------------------------

type chemMeta struct {
	Format   int               `json:"format"`
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Model    string            `json:"model"`
	Agent    string            `json:"agent"`
	Session  string            `json:"session"`
	Created  float64           `json:"created"`
	Updated  float64           `json:"updated"`
	Roots    []string          `json:"roots"`
	Messages []json.RawMessage `json:"messages"`
	Usage    map[string]any    `json:"usage,omitempty"` // the conversation's token usage so far (G13, optional)
	// Subagents (G14, optional): the subagents' records; absent in older notebooks.
	Subagents []SubagentRecord `json:"subagents,omitempty"`
	// Setup (G15, optional): the values of the setup cell.
	Setup *Setup `json:"setup,omitempty"`
}

type mdCell struct {
	CellType string         `json:"cell_type"`
	ID       string         `json:"id"`
	Metadata map[string]any `json:"metadata"`
	Source   []string       `json:"source"`
}

type codeCell struct {
	CellType       string         `json:"cell_type"`
	ID             string         `json:"id"`
	Metadata       map[string]any `json:"metadata"`
	ExecutionCount *int           `json:"execution_count"`
	Outputs        []any          `json:"outputs"`
	Source         []string       `json:"source"`
}

func lines(s string) []string {
	if s == "" {
		return []string{}
	}
	out := strings.SplitAfter(s, "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func joinSource(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return strings.Join(l, "")
	}
	return ""
}

// --- messages -------------------------------------------------------------------------------------

type call struct {
	ID, Name, Arguments string
}

type message struct {
	Role    string
	Text    string
	Calls   []call
	CallRef string // tool_call_id of a tool message
}

func decodeMessage(raw json.RawMessage) message {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return message{}
	}
	out := message{}
	out.Role, _ = m["role"].(string)
	out.CallRef, _ = m["tool_call_id"].(string)
	switch c := m["content"].(type) {
	case string:
		out.Text = c
	case []any:
		var parts []string
		for _, p := range c {
			if pm, ok := p.(map[string]any); ok {
				if t, ok := pm["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		out.Text = strings.Join(parts, "\n")
	}
	if list, ok := m["tool_calls"].([]any); ok {
		for _, c := range list {
			cm, _ := c.(map[string]any)
			fn, _ := cm["function"].(map[string]any)
			id, _ := cm["id"].(string)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			out.Calls = append(out.Calls, call{id, name, args})
		}
	}
	return out
}

// UserTurns is how many messages of the list the user wrote (typed text or attachments).
func UserTurns(messages []json.RawMessage) int {
	n := 0
	for _, raw := range messages {
		if m := decodeMessage(raw); m.Role == "user" && SplitUser(m.Text).HasUser {
			n++
		}
	}
	return n
}

var executeTargets = map[string]string{
	"execute_python": targetChemotion, "execute_jupyter": targetJupyter, "start_jupyter_job": targetJob,
}

var defaultPurposes = map[string]string{
	targetChemotion: "Run code against Chemotion", targetJupyter: "Run code in JupyterLab",
	targetJob: "Start a background job in JupyterLab",
}

func decodeArgs(raw string) map[string]any {
	if raw == "" {
		return map[string]any{}
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil || m == nil {
		return map[string]any{}
	}
	return m
}

// synthesize makes the card of an execute_* call nobody recorded (a conversation of the old format):
// the code from the call's arguments, the tool answer as the output.
func synthesize(c call, answer string, hasAnswer bool, number, turn int) (Card, bool) {
	target, ok := executeTargets[c.Name]
	if !ok {
		return Card{}, false
	}
	args := decodeArgs(c.Arguments)
	purpose, _ := args["purpose"].(string)
	code, _ := args["code"].(string)
	card := Card{CallID: c.ID, Turn: turn, Number: number, RawPurpose: purpose, Purpose: purpose, Target: target,
		Tool: c.Name, Language: "python", Code: code, Synthesized: true, Stdout: answer}
	if purpose == "" {
		card.Purpose = defaultPurposes[target]
	}
	switch target {
	case targetJupyter:
		card.Tag = "JupyterLab"
	case targetJob:
		card.Tag = "JupyterLab job"
	}
	switch {
	case !hasAnswer || strings.HasPrefix(answer, "Not run:"):
		card.State, card.Status, card.Decision = StateAbandoned, "Not run.", "abandoned"
	case strings.HasPrefix(answer, "The user rejected the"):
		card.State, card.Status, card.Decision = StateRejected, RejectedStatus(answer), "rejected"
		card.Stdout = ""
		card.Notes = []string{answer}
	case strings.Contains(answer, tools.RanText):
		card.State, card.Status = StateDone, "Ran."
		ok := true
		card.OK = &ok
	default:
		card.State, card.Status = StateFailed, "Failed."
		ok := false
		card.OK = &ok
	}
	return card, true
}

// RejectedStatus is a rejected card's status from the tool answer the model got (executor.RejectedText,
// the Python app's text too), as a live card shows it: "Rejected: <reason>. The <noun> did not run.".
func RejectedStatus(answer string) string {
	const prefix, sep, marker = "The user rejected the ", "; it did not run.", " Reason: "
	noun := "code"
	rest, ok := strings.CutPrefix(answer, prefix)
	if !ok {
		return "Rejected. The code did not run."
	}
	if i := strings.Index(rest, sep); i > 0 {
		noun, rest = rest[:i], rest[i+len(sep):]
	}
	status := "Rejected"
	if reason, found := strings.CutPrefix(rest, marker); found && strings.TrimSpace(reason) != "" {
		status += ": " + strings.TrimSpace(reason)
	}
	return status + ". The " + noun + " did not run."
}

// Complete returns the cards of d plus, for a Legacy doc (a conversation saved before cards existed),
// one made from the messages for every execute_* call that has none.
func Complete(d *Doc) []Card {
	cards := append([]Card(nil), d.Cards...)
	if !d.Legacy {
		return cards
	}
	have := map[string]int{} // recorded cards per call id (a provider may repeat ids across turns)
	number := 0
	for _, c := range cards {
		if c.CallID != "" {
			have[c.CallID]++
		}
		number = max(number, c.Number)
	}
	msgs := make([]message, len(d.Messages))
	answers := map[string]string{}
	for i, raw := range d.Messages {
		msgs[i] = decodeMessage(raw)
		if msgs[i].Role == "tool" && msgs[i].CallRef != "" {
			answers[msgs[i].CallRef] = msgs[i].Text
		}
	}
	turns := 0
	for _, m := range msgs {
		if m.Role == "user" && SplitUser(m.Text).HasUser {
			turns++
		}
		for _, c := range m.Calls {
			if c.ID == "" {
				continue
			}
			if have[c.ID] > 0 {
				have[c.ID]--
				continue
			}
			answer, ok := answers[c.ID]
			number++
			if card, made := synthesize(c, answer, ok, number, turns); made {
				cards = append(cards, card)
			} else {
				number--
			}
		}
	}
	return cards
}

// --- writing --------------------------------------------------------------------------------------

type builder struct {
	cells []any
	n     int
}

func (b *builder) id() string {
	b.n++
	return fmt.Sprintf("cell-%d", b.n)
}

func (b *builder) markdown(role, text string, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["role"] = role
	b.cells = append(b.cells, mdCell{"markdown", b.id(), map[string]any{"chemassistent": meta}, lines(text)})
}

func (b *builder) code(c Card) {
	meta := map[string]any{}
	raw, _ := json.Marshal(c)
	_ = json.Unmarshal(raw, &meta)
	meta["role"] = RoleCode
	var count *int
	if c.State == StateDone || c.State == StateFailed {
		n := c.Number
		count = &n
	}
	outputs := []any{}
	if c.Stdout != "" {
		outputs = append(outputs, map[string]any{"output_type": "stream", "name": "stdout", "text": lines(c.Stdout)})
	}
	if c.Error != "" {
		first, _, _ := strings.Cut(c.Error, "\n")
		outputs = append(outputs, map[string]any{"output_type": "error", "ename": "Error", "evalue": first, "traceback": []string{c.Error}})
	}
	if c.HasValue {
		outputs = append(outputs, map[string]any{"output_type": "execute_result", "execution_count": count,
			"metadata": map[string]any{}, "data": map[string]any{"text/plain": c.Value}})
	}
	if len(bytes.TrimSpace(c.Result)) > 0 && string(bytes.TrimSpace(c.Result)) != "null" {
		var compact bytes.Buffer
		_ = json.Compact(&compact, c.Result)
		outputs = append(outputs, map[string]any{"output_type": "display_data", "metadata": map[string]any{"chemassistent": "result"},
			"data": map[string]any{"application/json": json.RawMessage(compact.Bytes()), "text/plain": compact.String()}})
	}
	for _, image := range c.Images {
		outputs = append(outputs, map[string]any{"output_type": "display_data", "metadata": map[string]any{},
			"data": map[string]any{"image/png": image, "text/plain": "<figure>"}})
	}
	for _, text := range c.Omitted {
		outputs = append(outputs, map[string]any{"output_type": "display_data", "metadata": map[string]any{"chemassistent": "omitted"},
			"data": map[string]any{"text/plain": text}})
	}
	b.cells = append(b.cells, codeCell{"code", b.id(), map[string]any{"chemassistent": meta}, count, outputs, lines(c.Code)})
}

// Marshal is the notebook file of d (indent 1 like nbformat, ending in a newline).
func Marshal(d *Doc) ([]byte, error) {
	cards := capFigures(Complete(d))
	byCall := map[string][]int{} // in order: a repeated id takes its cards one after the other
	bySub := map[string][]int{}  // a subagent's cards (their call ids are the child's own)
	for i, c := range cards {
		switch {
		case c.Subagent != "":
			bySub[c.Subagent] = append(bySub[c.Subagent], i)
		case c.CallID != "":
			byCall[c.CallID] = append(byCall[c.CallID], i)
		}
	}
	queues := SubagentQueues(d.Subagents)
	emitted := make([]bool, len(d.Subagents))
	listed := map[int]bool{}
	for _, q := range queues {
		for _, i := range q {
			listed[i] = true
		}
	}
	used := make([]bool, len(cards))
	emitCard := func(b *builder, i int) {
		if !used[i] {
			used[i] = true
			b.code(cards[i])
		}
	}
	orphans := func(b *builder, turn int) {
		for i, c := range cards {
			if !used[i] && c.CallID == "" && c.Subagent == "" && c.Turn == turn {
				emitCard(b, i)
			}
		}
	}
	notes := append([]Note(nil), d.Notes...)
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].After < notes[j].After })
	next := 0
	b := &builder{cells: []any{}}
	var setup *Setup
	if d.Setup != nil {
		clean := *d.Setup
		clean.ELNURL = SafeURL(clean.ELNURL) // no user info or query in the file
		setup = &clean
		b.setup(clean)
	}
	emitNotes := func(upTo int) {
		for next < len(notes) && notes[next].After <= upTo {
			n := notes[next]
			next++
			b.markdown(RoleNote, n.Text, map[string]any{"after": n.After, "icon": n.Icon, "css": n.CSS})
		}
	}
	emitSub := func(i int) {
		emitted[i] = true
		rec := &d.Subagents[i]
		b.markdown(RoleSubagent, fmt.Sprintf("**↳ Subagent %d:** %s", rec.Index, rec.Task),
			map[string]any{"id": rec.ID, "index": rec.Index})
		for _, i := range bySub[rec.ID] {
			emitCard(b, i)
		}
		text := rec.Answer
		if rec.State == SubagentFailed || (text == "" && rec.Error != "") {
			text = fmt.Sprintf("**Subagent %d failed:** %s", rec.Index, rec.Error)
		} else if text == "" {
			text = fmt.Sprintf("Subagent %d %s.", rec.Index, rec.State)
		}
		b.markdown(RoleSubagentAnswer, text, map[string]any{"id": rec.ID, "index": rec.Index, "state": rec.State})
	}
	turns := 0
	for i, raw := range d.Messages {
		emitNotes(i)
		m := decodeMessage(raw)
		switch m.Role {
		case "user":
			p := SplitUser(m.Text)
			switch {
			case p.Skip:
			case p.Stopped:
				b.markdown(RoleNote, "Stopped after many tool calls.", map[string]any{"derived": true})
			default:
				for _, report := range p.Reports {
					b.markdown(RoleNote, report, map[string]any{"derived": true, "kind": "job-report"})
				}
				if p.HasUser {
					meta := map[string]any{}
					if len(p.Paths) > 0 {
						meta["attachments"] = p.Paths
					}
					if len(p.Selected) > 0 {
						meta["selected"] = p.Selected
					}
					b.markdown(RoleUser, UserBox(p.Typed, p.Paths), meta)
					turns++
					orphans(b, turns)
				}
			}
		case "assistant":
			if strings.TrimSpace(m.Text) != "" {
				b.markdown(RoleAssistant, m.Text, nil)
			}
			for _, c := range m.Calls {
				if q := queues[c.ID]; c.Name == "delegate_task" && c.ID != "" && len(q) > 0 {
					emitSub(q[0])
					queues[c.ID] = q[1:]
					continue
				}
				if queue := byCall[c.ID]; c.ID != "" && len(queue) > 0 {
					emitCard(b, queue[0])
					byCall[c.ID] = queue[1:]
				}
			}
		}
	}
	emitNotes(len(d.Messages) + 1<<30)
	for i := range d.Subagents { // a record without a matching call goes at the end
		if !emitted[i] && (listed[i] || d.Subagents[i].ID == "") {
			emitSub(i)
		}
	}
	for i := range cards {
		emitCard(b, i)
	}

	messages := d.Messages
	if messages == nil {
		messages = []json.RawMessage{}
	}
	roots := d.Roots
	if roots == nil {
		roots = []string{}
	}
	out := map[string]any{
		"cells": b.cells,
		"metadata": map[string]any{
			"kernelspec":    map[string]any{"name": "python3", "display_name": "Python 3", "language": "python"},
			"language_info": map[string]any{"name": "python"},
			"chemassistent": chemMeta{Format: FormatVersion, ID: d.ID, Title: d.Title, Model: d.Model, Agent: d.Agent, Session: d.Session,
				Created: d.Created, Updated: d.Updated, Roots: roots, Messages: messages, Usage: d.Usage, Subagents: d.Subagents, Setup: setup},
		},
		"nbformat": 4, "nbformat_minor": 5,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// --- reading --------------------------------------------------------------------------------------

type rawCell struct {
	CellType string `json:"cell_type"`
	Metadata struct {
		Chemassistent json.RawMessage `json:"chemassistent"`
	} `json:"metadata"`
	Source  json.RawMessage `json:"source"`
	Outputs []rawOutput     `json:"outputs"`
}

type rawOutput struct {
	OutputType string                     `json:"output_type"`
	Name       string                     `json:"name"`
	Text       json.RawMessage            `json:"text"`
	Data       map[string]json.RawMessage `json:"data"`
	Metadata   map[string]json.RawMessage `json:"metadata"`
	Evalue     string                     `json:"evalue"`
	Traceback  []string                   `json:"traceback"`
}

// Parse reads a notebook file. Anything that is not a ChemAssistent conversation notebook gives
// ErrNotNotebook.
func Parse(data []byte) (*Doc, error) {
	var nb struct {
		NBFormat int       `json:"nbformat"`
		Cells    []rawCell `json:"cells"`
		Metadata struct {
			Chemassistent *chemMeta `json:"chemassistent"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &nb); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotNotebook, err)
	}
	if nb.NBFormat != 4 || nb.Metadata.Chemassistent == nil {
		return nil, ErrNotNotebook
	}
	m := nb.Metadata.Chemassistent
	d := &Doc{ID: m.ID, Title: m.Title, Model: m.Model, Agent: m.Agent, Session: m.Session, Created: m.Created,
		Updated: m.Updated, Roots: m.Roots, Messages: m.Messages, Usage: m.Usage, Subagents: m.Subagents, Setup: m.Setup}
	if d.Agent == "" {
		d.Agent = "api"
	}
	for _, cell := range nb.Cells {
		if len(cell.Metadata.Chemassistent) == 0 {
			continue
		}
		var role struct {
			Role    string `json:"role"`
			Derived bool   `json:"derived"`
		}
		if json.Unmarshal(cell.Metadata.Chemassistent, &role) != nil {
			continue
		}
		switch {
		case cell.CellType == "code" && role.Role == RoleCode:
			var c Card
			if json.Unmarshal(cell.Metadata.Chemassistent, &c) != nil {
				continue
			}
			c.Code = joinSource(cell.Source)
			readOutputs(&c, cell.Outputs)
			d.Cards = append(d.Cards, c)
		case cell.CellType == "markdown" && role.Role == RoleNote && !role.Derived:
			var n Note
			if json.Unmarshal(cell.Metadata.Chemassistent, &n) != nil {
				continue
			}
			n.Text = joinSource(cell.Source)
			d.Notes = append(d.Notes, n)
		}
	}
	return d, nil
}

func readOutputs(c *Card, outputs []rawOutput) {
	for _, o := range outputs {
		switch o.OutputType {
		case "stream":
			c.Stdout += joinSource(o.Text)
		case "error":
			if len(o.Traceback) > 0 {
				c.Error = strings.Join(o.Traceback, "\n")
			} else {
				c.Error = o.Evalue
			}
		case "execute_result":
			c.HasValue = true
			c.Value = joinSource(o.Data["text/plain"])
		case "display_data":
			if string(o.Metadata["chemassistent"]) == `"omitted"` {
				c.Omitted = append(c.Omitted, joinSource(o.Data["text/plain"]))
			} else if string(o.Metadata["chemassistent"]) == `"result"` {
				var compact bytes.Buffer
				if json.Compact(&compact, o.Data["application/json"]) == nil {
					c.Result = json.RawMessage(compact.Bytes())
				}
			} else if img, ok := o.Data["image/png"]; ok {
				c.Images = append(c.Images, strings.Join(strings.Fields(joinSource(img)), ""))
			}
		}
	}
}

// capFigures moves the figures above MaxFigureBytes out of the cards (a copy): each leaves a text
// "figure not stored (n MB)" in Omitted.
func capFigures(cards []Card) []Card {
	out := make([]Card, len(cards))
	for i, c := range cards {
		out[i] = c
		var kept []string
		changed := false
		for _, image := range c.Images {
			if size := len(image) / 4 * 3; size > MaxFigureBytes {
				changed = true
				out[i].Omitted = append(append([]string(nil), out[i].Omitted...),
					fmt.Sprintf("figure not stored (%.1f MB); the file stays in the exchange folder", float64(size)/(1<<20)))
				continue
			}
			kept = append(kept, image)
		}
		if changed {
			out[i].Images = kept
		}
	}
	return out
}
