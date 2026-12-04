// Package replay is the GTK-free part of ChatPanel.replay() (app.py replay_chunk, clip_answer):
// a saved conversation is shown in chunks from the end, long answers clipped, because GTK 3
// lays out every wrapped label and a long history froze the window for seconds.
package replay

import (
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

const (
	// Chars is the text a replay step shows (REPLAY_CHARS), Items at most how many messages
	// (REPLAY_ITEMS), MessageChars the longest answer shown whole (REPLAY_MESSAGE_CHARS).
	Chars        = 10000
	Items        = 60
	MessageChars = 2000
)

// Item is one thing a replay shows (app.replay_items): Kind "user" (Text, Paths = attachments,
// Selected = the Explorer selection sent with it), "assistant" (Text), "note" (Text, Icon, CSS) or
// "card" (Card: a finished code card from the notebook, shown read-only).
type Item struct {
	Kind     string
	Text     string
	Paths    []string
	Selected []string
	Icon     string
	CSS      string
	Card     *app.CardView
	// Kind "subagent" (G14): a finished subagent with its cards (Sub, SubCards).
	Sub      *app.SubagentView
	SubCards []app.CardView
}

// cost is what an item counts for in a chunk: its text (at most MessageChars), a note 100, a card its
// code and output (like a message).
func (it Item) cost() int {
	switch it.Kind {
	case "note":
		return 100
	case "subagent":
		n := utf8.RuneCountInString(it.Task())
		for _, c := range it.SubCards {
			n += utf8.RuneCountInString(c.Code)
			if r := c.Result; r != nil {
				n += utf8.RuneCountInString(r.Stdout) + utf8.RuneCountInString(r.Error) + len(r.Result)
			}
		}
		return min(n, MessageChars)
	case "card":
		if it.Card == nil {
			return 100
		}
		n := utf8.RuneCountInString(it.Card.Code)
		if r := it.Card.Result; r != nil {
			n += utf8.RuneCountInString(r.Stdout) + utf8.RuneCountInString(r.Error) + len(r.Result)
		}
		return min(n, MessageChars)
	}
	return min(utf8.RuneCountInString(it.Text), MessageChars)
}

// Chunk is how many items from the end of items the next replay step shows: about Chars of
// text, at most Items, at least one (0 for no items).
func Chunk(items []Item) int {
	size, count := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		cost := items[i].cost()
		if count > 0 && (size+cost > Chars || count >= Items) {
			break
		}
		size += cost
		count++
	}
	return count
}

// Clip is the start of a long answer (cut at a line end when one is near) and true, or "" and
// false when it is short enough to show whole. limit 0 = MessageChars.
func Clip(text string, limit int) (string, bool) {
	if limit == 0 {
		limit = MessageChars
	}
	text = strip(text)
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
	return rstrip(string(runes[:end])), true
}

// Task is a subagent item's task and answer (what counts for its size).
func (it Item) Task() string {
	if it.Sub == nil {
		return ""
	}
	return it.Sub.Task + it.Sub.Answer
}
