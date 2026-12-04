package app

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Limits of the input history (T36): the newest saved conversations that are read, and the messages kept.
const (
	SentHistoryConversations = 30
	SentHistoryMessages      = 500
)

// sentLog is the App's memory of what the user typed: the messages sent in this run (newest first) and
// the saved history, read once in the background. The zero value works.
type sentLog struct {
	mu      sync.Mutex
	noted   []string // newest first
	hist    []string // newest first, from the saved conversations
	started bool
	loaded  bool
	done    []func()
}

// userText is the text the user typed in a user message of the agent ("" = not typed by the user:
// view_page's images, the stopped note, job reports without text, MCP admin commands).
func userText(content any) string {
	parts := notebook.SplitUser(agent.MessageText(content))
	typed := strings.TrimSpace(parts.Typed)
	if !parts.HasUser || tools.MCPCommand(parts.Typed) || typed == AttachmentsOnlyText {
		return "" // AttachmentsOnlyText stands in for an empty input with attachments: nothing typed
	}
	return typed
}

// typedMessages is the typed texts of a message list, newest first.
func typedMessages(messages []agent.Message) []string {
	var out []string
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i]["role"] != "user" {
			continue
		}
		if t := userText(messages[i]["content"]); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// NoteSent remembers a message the user just sent (it goes to the front of the input history).
func (a *App) NoteSent(text string) {
	text = strings.TrimSpace(text)
	if text == "" || tools.MCPCommand(text) {
		return
	}
	a.sent.mu.Lock()
	a.sent.noted = append([]string{text}, a.sent.noted...)
	if len(a.sent.noted) > SentHistoryMessages {
		a.sent.noted = a.sent.noted[:SentHistoryMessages]
	}
	a.sent.mu.Unlock()
}

// LoadSentHistory reads the saved conversations once, off the calling thread; done (may be nil) is
// called from that goroutine when the history is in (at once when it already is).
func (a *App) LoadSentHistory(done func()) {
	s := &a.sent
	s.mu.Lock()
	if s.loaded {
		s.mu.Unlock()
		if done != nil {
			done()
		}
		return
	}
	if done != nil {
		s.done = append(s.done, done)
	}
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	go func() {
		var out []string
		for _, e := range history.Entries(SentHistoryConversations) {
			c := history.Load(e.ID)
			if c == nil {
				continue
			}
			for i := len(c.Messages) - 1; i >= 0 && len(out) < SentHistoryMessages; i-- {
				var m struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				}
				if json.Unmarshal(c.Messages[i], &m) != nil || m.Role != "user" {
					continue
				}
				if t := userText(m.Content); t != "" {
					out = append(out, t)
				}
			}
			if len(out) >= SentHistoryMessages {
				break
			}
		}
		s.mu.Lock()
		s.hist, s.loaded = out, true
		callbacks := s.done
		s.done = nil
		s.mu.Unlock()
		for _, f := range callbacks {
			f()
		}
	}()
}

// SentMessages are the user's own messages, newest first and without repeats: what was sent in this run,
// the open conversations (the active one first), then the saved history (read in the background by the
// first call; later calls include it).
func (a *App) SentMessages() []string {
	a.LoadSentHistory(nil)
	var sources [][]string
	a.sent.mu.Lock()
	sources = append(sources, append([]string(nil), a.sent.noted...))
	hist := a.sent.hist
	a.sent.mu.Unlock()
	current := a.Current()
	if current != nil {
		sources = append(sources, typedMessages(current.agent.Messages()))
	}
	for _, c := range a.Conversations() {
		if c != current {
			sources = append(sources, typedMessages(c.agent.Messages()))
		}
	}
	sources = append(sources, hist)
	seen := map[string]bool{}
	out := []string{}
	for _, src := range sources {
		for _, t := range src {
			if !seen[t] && len(out) < SentHistoryMessages {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}
