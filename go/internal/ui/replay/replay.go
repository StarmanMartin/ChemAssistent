// Package replay is the GTK-free part of ChatPanel.replay() (app.py replay_chunk, clip_answer):
// a saved conversation is shown in chunks from the end, long answers clipped, because GTK 3
// lays out every wrapped label and a long history froze the window for seconds.
package replay

import "unicode/utf8"

const (
	// Chars is the text a replay step shows (REPLAY_CHARS), Items at most how many messages
	// (REPLAY_ITEMS), MessageChars the longest answer shown whole (REPLAY_MESSAGE_CHARS).
	Chars        = 10000
	Items        = 60
	MessageChars = 2000
)

// Item is one thing a replay shows (app.replay_items): Kind "user" (Text, Paths = attachments,
// Selected = the Explorer selection sent with it), "assistant" (Text) or "note" (Text, Icon, CSS).
type Item struct {
	Kind     string
	Text     string
	Paths    []string
	Selected []string
	Icon     string
	CSS      string
}

// Chunk is how many items from the end of items the next replay step shows: about Chars of
// text, at most Items, at least one (0 for no items).
func Chunk(items []Item) int {
	size, count := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		cost := 100
		if items[i].Kind != "note" {
			cost = min(utf8.RuneCountInString(items[i].Text), MessageChars)
		}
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
