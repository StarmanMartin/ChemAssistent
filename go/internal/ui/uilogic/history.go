package uilogic

import "strings"

// InputHistory is the Up/Down walk through the messages the user sent before (T36), like a shell's
// history: Prev goes back (the first call keeps the draft), Next goes forward and ends with the draft.
// GTK-free; the widget decides when the keys count.
type InputHistory struct {
	items []string // newest first
	pos   int      // -1 = not walking, else the index of the shown item
	draft string
}

// NewInputHistory takes the messages newest first; repeats (same text after trimming) and empty ones are
// dropped, the first (newest) of a text stays.
func NewInputHistory(items []string) *InputHistory {
	h := &InputHistory{pos: -1}
	h.SetItems(items)
	return h
}

// SetItems replaces the messages (a walk in progress goes on at the same place).
func (h *InputHistory) SetItems(items []string) {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it != "" && !seen[it] {
			seen[it] = true
			out = append(out, it)
		}
	}
	h.items = out
	if h.pos >= len(out) {
		h.pos = len(out) - 1
	}
}

// Len is the number of messages.
func (h *InputHistory) Len() int { return len(h.items) }

// Walking says whether the text shown is a history entry.
func (h *InputHistory) Walking() bool { return h.pos >= 0 }

// Prev is the next older message; draft (the text now in the field) is kept at the first call. ok is false
// when there is none (no history, or already at the oldest).
func (h *InputHistory) Prev(draft string) (string, bool) {
	if h.pos < 0 {
		if len(h.items) == 0 {
			return "", false
		}
		h.draft = draft
	}
	if h.pos+1 >= len(h.items) {
		return "", false
	}
	h.pos++
	return h.items[h.pos], true
}

// Next is the next newer message; past the newest it returns the draft and ends the walk. ok is false
// when no walk is going on.
func (h *InputHistory) Next() (string, bool) {
	if h.pos < 0 {
		return "", false
	}
	h.pos--
	if h.pos < 0 {
		return h.draft, true
	}
	return h.items[h.pos], true
}

// Reset ends the walk (the user edited the text, or sent it).
func (h *InputHistory) Reset() { h.pos, h.draft = -1, "" }

// Add puts a sent message at the front (an equal older one moves there) and ends the walk.
func (h *InputHistory) Add(text string) {
	h.Reset()
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	out := make([]string, 0, len(h.items)+1)
	out = append(out, text)
	for _, it := range h.items {
		if it != text {
			out = append(out, it)
		}
	}
	h.items = out
}
