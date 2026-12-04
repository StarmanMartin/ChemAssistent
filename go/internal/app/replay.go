package app

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// What a replay shows: about ReplayChars of text, at most ReplayItems messages, one answer at most
// ReplayMessageChars (GTK 3 lays out every wrapped label slowly: a 176-message history froze the window
// for seconds), the rest behind "Show earlier messages".
const (
	ReplayChars        = 10000
	ReplayMaxItems     = 60
	ReplayMessageChars = 2000
)

// ReportSeparator joins several job reports in one message to the agent.
const ReportSeparator = notebook.ReportSeparator

// Replay item kinds.
const (
	KindUser      = "user"
	KindAssistant = "assistant"
	KindNote      = "note"
	KindCard      = "card"
	KindSubagent  = "subagent" // G14
)

// ReplayItem is one thing ChatPanel.replay shows: a user message (Text, Paths = its attachments,
// Selected = the Explorer selection sent with it), an answer (Text), a note (Text, Icon, CSS) or a
// finished card (Card: read-only, State done/failed/rejected/abandoned, Result with the output, as
// the notebook recorded it).
type ReplayItem struct {
	Kind     string
	Text     string
	Paths    []string
	Selected []string
	Icon     string
	CSS      string
	// Card is the finished code card of KindCard (G10 shared contract with the notebook worker): shown
	// read-only, no buttons.
	Card *CardView
	// Sub and SubCards are a finished subagent of KindSubagent (G14): its block, collapsed, with its cards
	// read-only; it comes where the parent called delegate_task.
	Sub      *SubagentView
	SubCards []CardView
}

func note(text, icon, css string) ReplayItem {
	return ReplayItem{Kind: KindNote, Text: text, Icon: icon, CSS: css}
}

// ReplayItems is replay_items(): what the chat shows again for Agent.messages (without the system
// prompt), oldest first.
func ReplayItems(messages []agent.Message) []ReplayItem {
	return ReplayItemsWith(messages, nil, nil, "")
}

// ReplayItemsWith is ReplayItems with what the notebook recorded: an execute_* call that has a card
// record shows the card (code and output) instead of its note, a card without a call id (a CLI
// agent's) follows the user message of its turn, and the notes come where they were.
func ReplayItemsWith(messages []agent.Message, cards []notebook.Card, notes []notebook.Note, exchange string) []ReplayItem {
	return ReplayItemsFull(messages, cards, notes, exchange, nil)
}

// ReplayItemsFull is ReplayItemsWith plus the subagents (G14): a delegate_task call that has a record
// shows the subagent's block with its cards (cards with Subagent set never belong to the main agent's
// calls); a record without a matching call goes at the end.
func ReplayItemsFull(messages []agent.Message, cards []notebook.Card, notes []notebook.Note, exchange string, subs []notebook.SubagentRecord) []ReplayItem {
	byCall := map[string][]int{} // a repeated call id takes its cards one after the other
	subCards := map[string][]int{}
	for i, card := range cards {
		switch {
		case card.Subagent != "":
			subCards[card.Subagent] = append(subCards[card.Subagent], i)
		case card.CallID != "":
			byCall[card.CallID] = append(byCall[card.CallID], i)
		}
	}
	queues := notebook.SubagentQueues(subs) // per delegate_task call id, in order
	used := make([]bool, len(cards))
	var items []ReplayItem
	addCard := func(i int) {
		if !used[i] {
			used[i] = true
			view := ViewOf(cards[i], exchange)
			items = append(items, ReplayItem{Kind: KindCard, Card: &view})
		}
	}
	shownSub := map[string]bool{}
	addSub := func(rec *notebook.SubagentRecord) {
		if shownSub[rec.ID] {
			return
		}
		shownSub[rec.ID] = true
		view := viewOfRecord(*rec)
		item := ReplayItem{Kind: KindSubagent, Sub: &view}
		for _, i := range subCards[rec.ID] {
			if !used[i] {
				used[i] = true
				item.SubCards = append(item.SubCards, ViewOf(cards[i], exchange))
			}
		}
		items = append(items, item)
	}
	sorted := append([]notebook.Note(nil), notes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].After < sorted[j].After })
	nextNote := 0
	addNotes := func(upTo int) {
		for nextNote < len(sorted) && sorted[nextNote].After <= upTo {
			n := sorted[nextNote]
			nextNote++
			items = append(items, note(n.Text, n.Icon, n.CSS))
		}
	}
	turns := 0
	for index, message := range messages {
		addNotes(index)
		role, _ := message["role"].(string)
		content := message["content"]
		if list := listOf(content); list != nil && role == "user" {
			content = agent.MessageText(content)
		}
		if text, ok := content.(string); ok && role == "user" {
			parts := notebook.SplitUser(text)
			switch {
			case parts.Skip:
				continue // view_page's images: the tool call has its note
			case parts.Stopped:
				items = append(items, note("Stopped after many tool calls.", IconError, CSSError))
				continue
			}
			for _, report := range parts.Reports {
				items = append(items, note(firstLine(report), IconJob, CSSDim))
			}
			if !parts.HasUser {
				continue
			}
			items = append(items, ReplayItem{Kind: KindUser, Text: parts.Typed, Paths: parts.Paths, Selected: parts.Selected})
			turns++
			for i, card := range cards {
				if card.CallID == "" && card.Subagent == "" && card.Turn == turns {
					addCard(i)
				}
			}
		} else if role == "assistant" {
			if text, ok := content.(string); ok && tools.PyStrip(text) != "" {
				items = append(items, ReplayItem{Kind: KindAssistant, Text: text})
			}
			for _, call := range toolCalls(message) {
				if id, _ := call["id"].(string); id != "" {
					if queue := byCall[id]; len(queue) > 0 {
						addCard(queue[0])
						byCall[id] = queue[1:]
						continue
					}
				}
				function, _ := call["function"].(map[string]any)
				name, _ := function["name"].(string)
				arguments := decodeArguments(function["arguments"])
				if id, _ := call["id"].(string); name == "delegate_task" && id != "" && len(queues[id]) > 0 {
					addSub(&subs[queues[id][0]])
					queues[id] = queues[id][1:]
					continue
				}
				switch name {
				case "execute_python", "execute_jupyter", "start_jupyter_job":
					purpose, _ := arguments["purpose"].(string)
					if purpose == "" {
						purpose = "Code"
					}
					items = append(items, note(purpose, IconRun, CSSDim))
				default:
					items = append(items, note(tools.ToolSummary(name, arguments), IconNote, CSSDim))
				}
			}
		}
	}
	addNotes(len(messages) + 1<<30)
	for i := range subs { // records without a matching call, in saved order (addSub skips shown IDs)
		if subs[i].ID != "" {
			addSub(&subs[i])
		}
	}
	for i := range cards {
		addCard(i)
	}
	return items
}

func listOf(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case []agent.Message:
		out := make([]any, len(x))
		for i, m := range x {
			out[i] = m
		}
		return out
	}
	return nil
}

func toolCalls(message agent.Message) []map[string]any {
	var out []map[string]any
	for _, c := range listOf(message["tool_calls"]) {
		if m, ok := c.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// decodeArguments is json.loads(arguments or "{}") when it is an object, else {}.
func decodeArguments(raw any) map[string]any {
	text, _ := raw.(string)
	if text == "" {
		text = "{}"
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return map[string]any{}
	}
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func cost(item ReplayItem) int {
	if item.Kind == KindNote {
		return 100
	}
	if item.Kind == KindSubagent && item.Sub != nil {
		n := utf8.RuneCountInString(item.Sub.Task) + utf8.RuneCountInString(item.Sub.Answer)
		for _, c := range item.SubCards {
			n += utf8.RuneCountInString(c.Code)
			if r := c.Result; r != nil {
				n += utf8.RuneCountInString(r.Stdout) + utf8.RuneCountInString(r.Error) + len(r.Result)
			}
		}
		return min(n, ReplayMessageChars)
	}
	if item.Kind == KindCard && item.Card != nil {
		n := utf8.RuneCountInString(item.Card.Code)
		if r := item.Card.Result; r != nil {
			n += utf8.RuneCountInString(r.Stdout) + utf8.RuneCountInString(r.Error) + len(r.Result)
		}
		return min(n, ReplayMessageChars)
	}
	return min(utf8.RuneCountInString(item.Text), ReplayMessageChars)
}

// ReplayChunk is replay_chunk(): how many items from the end of items the next step shows: about
// ReplayChars of text, at most ReplayMaxItems, at least one.
func ReplayChunk(items []ReplayItem) int {
	size, count := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		c := cost(items[i])
		if count > 0 && (size+c > ReplayChars || count >= ReplayMaxItems) {
			break
		}
		size += c
		count++
	}
	return count
}

// ClipAnswer is clip_answer(): the start of a long answer (cut at a line end when one is near), and
// false when it is short enough to show whole. limit 0 = ReplayMessageChars.
func ClipAnswer(text string, limit int) (string, bool) {
	if limit <= 0 {
		limit = ReplayMessageChars
	}
	text = tools.PyStrip(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return "", false
	}
	cut := -1
	for i := limit - 1; i >= 0; i-- {
		if runes[i] == '\n' {
			cut = i
			break
		}
	}
	end := limit
	if cut >= limit/2 {
		end = cut
	}
	return strings.TrimRight(string(runes[:end]), " \t\r\n\v\f\x1c\x1d\x1e\x1f\x85   "), true
}

// Replayer hands out a saved conversation's items in chunks, the newest chunk first (ChatPanel.replay
// and _show_earlier).
type Replayer struct{ earlier []ReplayItem }

// NewReplayer prepares the replay of messages (Agent.messages without the system prompt).
func NewReplayer(messages []agent.Message) *Replayer {
	return &Replayer{earlier: ReplayItems(messages)}
}

// NewReplayerFull is NewReplayerWith plus the subagents' records (G14).
func NewReplayerFull(messages []agent.Message, cards []notebook.Card, notes []notebook.Note, exchange string, subs []notebook.SubagentRecord) *Replayer {
	return &Replayer{earlier: ReplayItemsFull(messages, cards, notes, exchange, subs)}
}

// NewReplayerWith is NewReplayer with the notebook's card records and notes.
func NewReplayerWith(messages []agent.Message, cards []notebook.Card, notes []notebook.Note, exchange string) *Replayer {
	return &Replayer{earlier: ReplayItemsWith(messages, cards, notes, exchange)}
}

// Next is the next chunk, oldest first, to put above what is shown; empty when nothing is left.
func (r *Replayer) Next() []ReplayItem {
	count := ReplayChunk(r.earlier)
	cut := len(r.earlier) - count
	chunk := r.earlier[cut:]
	r.earlier = r.earlier[:cut]
	return chunk
}

// Remaining is the number of items not shown yet ("Show earlier messages (n more)").
func (r *Replayer) Remaining() int { return len(r.earlier) }

// pyIsSpace is Python's str.isspace for one character.
func pyIsSpace(r rune) bool {
	switch {
	case r >= 0x1c && r <= 0x1f:
		return true
	}
	return unicode.IsSpace(r)
}

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }
