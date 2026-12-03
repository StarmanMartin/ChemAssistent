package app

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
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
const ReportSeparator = "\n\n---\n\n"

// Replay item kinds.
const (
	KindUser      = "user"
	KindAssistant = "assistant"
	KindNote      = "note"
	KindCard      = "card"
)

// ReplayItem is one thing ChatPanel.replay shows: a user message (Text, Paths = its attachments,
// Selected = the Explorer selection sent with it), an answer (Text) or a note (Text, Icon, CSS).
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
}

func note(text, icon, css string) ReplayItem {
	return ReplayItem{Kind: KindNote, Text: text, Icon: icon, CSS: css}
}

// ReplayItems is replay_items(): what the chat shows again for Agent.messages (without the system
// prompt), oldest first.
func ReplayItems(messages []agent.Message) []ReplayItem {
	var items []ReplayItem
	for _, message := range messages {
		role, _ := message["role"].(string)
		content := message["content"]
		if list := listOf(content); list != nil && role == "user" {
			content = agent.MessageText(content)
		}
		if text, ok := content.(string); ok && role == "user" {
			if strings.HasPrefix(text, agent.ImagesNote) {
				continue // view_page's images: the tool call has its note
			}
			if text == tools.StoppedNote {
				items = append(items, note("Stopped after many tool calls.", IconError, CSSError))
				continue
			}
			if strings.HasPrefix(text, jobs.ReportHeader) {
				reports, rest, _ := strings.Cut(text[len(jobs.ReportHeader):], jobs.UserText)
				for _, item := range strings.Split(reports, ReportSeparator) {
					items = append(items, note(firstLine(item), IconJob, CSSDim))
				}
				if rest == "" {
					continue
				}
				text = rest
			}
			typed, listed, _ := strings.Cut(text, tools.AttachmentNote)
			var paths []string
			for _, line := range tools.PySplitlines(listed) {
				if strings.HasPrefix(line, "- ") {
					path, _, _ := strings.Cut(line[2:], " (")
					paths = append(paths, strings.TrimRight(path, "/\\"))
				}
			}
			typed, selection, _ := strings.Cut(typed, prompts.SelectionNoteHead)
			var selected []string
			for _, line := range tools.PySplitlines(selection) {
				if strings.HasPrefix(line, "- ") {
					selected = append(selected, line[2:])
				}
			}
			items = append(items, ReplayItem{Kind: KindUser, Text: typed, Paths: paths, Selected: selected})
		} else if role == "assistant" {
			if text, ok := content.(string); ok && tools.PyStrip(text) != "" {
				items = append(items, ReplayItem{Kind: KindAssistant, Text: text})
			}
			for _, call := range toolCalls(message) {
				function, _ := call["function"].(map[string]any)
				name, _ := function["name"].(string)
				arguments := decodeArguments(function["arguments"])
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
