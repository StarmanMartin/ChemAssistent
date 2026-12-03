package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

// States of a card replayed from the notebook (besides done and failed): the user rejected it, or the
// assistant stopped (or the conversation closed) before it ran.
const (
	StateRejected  = notebook.StateRejected
	StateAbandoned = notebook.StateAbandoned
)

// ViewOf is a recorded card as the UI shows it in a replayed conversation: read-only (Editable and
// Actions false, never Running), Code = the code that ran, Result as for a live card.
func ViewOf(rec notebook.Card) CardView {
	info := TargetOf(rec.Target)
	language := rec.Language
	if language == "" {
		language = "python"
	}
	badge := ""
	switch rec.Auto {
	case AutoReadOnly:
		badge = "auto · read-only"
	case AutoAlways:
		badge = "auto-run"
	}
	view := CardView{Number: rec.Number, Purpose: rec.Purpose, RawPurpose: rec.RawPurpose, Code: rec.Code, Language: language,
		Target: rec.Target, Tool: rec.Tool, Tag: rec.Tag, Time: rec.Time, Auto: rec.Auto, AutoBadge: badge, AutoReason: rec.AutoReason,
		RunLabel: info.RunLabel, RunTooltip: info.RunTooltip, Noun: info.Noun, State: rec.State, Status: rec.Status}
	if view.Purpose == "" {
		view.Purpose = info.Default
	}
	if rec.State == notebook.StateDone || rec.State == notebook.StateFailed {
		result := &CardResult{OK: rec.State == notebook.StateDone, Stdout: rec.Stdout, Error: rec.Error, Value: rec.Value,
			HasValue: rec.HasValue, Images: rec.Images, ExchangedFiles: rec.Files, Notes: rec.Notes, NotebookURL: rec.NotebookURL,
			Job: rec.Job, NewKernel: rec.NewKernel}
		if rec.OK != nil {
			result.OK = *rec.OK
		}
		if len(rec.Result) > 0 {
			result.Result = rec.Result
		}
		view.Result = result
	}
	return view
}

// record is the card as the notebook keeps it (c.mu held). A card that never ran has no outputs.
func (c *Card) record() notebook.Card {
	view := c.view()
	rec := notebook.Card{CallID: c.callID, Turn: c.turn, Number: c.number, Purpose: view.Purpose, RawPurpose: c.req.Purpose,
		Tool: view.Tool, Target: c.req.Target, Tag: view.Tag, Language: view.Language, Time: view.Time, Auto: c.auto,
		AutoReason: c.reason, Status: c.status, Decision: c.decision, DurationS: c.duration, OK: c.ok, Code: c.req.Code}
	if c.ran != "" {
		rec.Code = c.ran
		if c.ran != c.req.Code {
			rec.OriginalCode = c.req.Code
		}
	}
	switch {
	case c.state == StateDone:
		rec.State = notebook.StateDone
	case c.state == StateFailed && c.decision == "rejected":
		rec.State = notebook.StateRejected
	case c.state == StateFailed && c.abandoned:
		rec.State = notebook.StateAbandoned
	case c.state == StateFailed:
		rec.State = notebook.StateFailed
	default: // waiting or running: only saved while the conversation closes
		rec.State, rec.Status, rec.Decision = notebook.StateAbandoned, "Not run: the conversation was closed.", "abandoned"
	}
	if r := c.result; r != nil && (rec.State == notebook.StateDone || rec.State == notebook.StateFailed) {
		rec.Stdout, rec.Error, rec.Result = r.Stdout, r.Error, r.Result
		rec.Value, rec.HasValue, rec.Images = r.Value, r.HasValue, r.Images
		rec.Files, rec.Notes, rec.NotebookURL, rec.Job, rec.NewKernel = r.ExchangedFiles, r.Notes, r.NotebookURL, r.Job, r.NewKernel
	}
	return rec
}

// recordCard remembers the card's outcome for the notebook (a finished or rejected card).
func (c *Conversation) recordCard(card *Card) {
	card.mu.Lock()
	rec := card.record()
	card.mu.Unlock()
	c.mu.Lock()
	c.putRecord(rec)
	c.mu.Unlock()
}

// putRecord replaces the record with the same number or appends it (c.mu held).
func (c *Conversation) putRecord(rec notebook.Card) {
	for i := range c.records {
		if c.records[i].Number == rec.Number {
			c.records[i] = rec
			c.recordsDirty = true
			return
		}
	}
	c.records = append(c.records, rec)
	c.recordsDirty = true
}

// cardRecords is what the notebook gets: the recorded cards, and, while the conversation closes, the
// cards that never got their answer as abandoned.
func (c *Conversation) cardRecords() []notebook.Card {
	c.mu.Lock()
	out := append([]notebook.Card(nil), c.records...)
	cards := append([]*Card(nil), c.cards...)
	c.mu.Unlock()
	if !c.closed.Load() {
		return out
	}
	for _, card := range cards {
		card.mu.Lock()
		pending := card.state == StateWaiting || card.state == StateRunning
		var rec notebook.Card
		if pending {
			rec = card.record()
		}
		card.mu.Unlock()
		if !pending {
			continue
		}
		replaced := false
		for i := range out {
			if out[i].Number == rec.Number {
				out[i], replaced = rec, true
			}
		}
		if !replaced {
			out = append(out, rec)
		}
	}
	return out
}

// addNote remembers a line of the chat that is no message, for the notebook.
func (c *Conversation) addNote(n Note) {
	after := len(c.agent.Messages()) - 1
	c.mu.Lock()
	c.notes = append(c.notes, notebook.Note{After: after, Text: n.Text, Icon: n.Icon, CSS: n.CSS})
	c.recordsDirty = true
	c.mu.Unlock()
}

func rawMessages(messages []agent.Message) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(messages))
	for _, m := range messages {
		raw, err := json.Marshal(m)
		if err == nil {
			out = append(out, raw)
		}
	}
	return out
}

// turnCount is how many user messages the conversation has so far (a card's Turn).
func (c *Conversation) turnCount() int {
	messages := c.agent.Messages()
	if len(messages) > 0 {
		messages = messages[1:]
	}
	return notebook.UserTurns(rawMessages(messages))
}

// --- the copy in JupyterLab (T28) ---------------------------------------------------------------

// ConversationCopyTimeout bounds one upload of the notebook copy.
const ConversationCopyTimeout = 30 * time.Second

type conversationUploader interface {
	PutConversation(ctx context.Context, data []byte) error
}

func (c *Conversation) uploader() conversationUploader {
	if c.runner == nil {
		return nil
	}
	if u, ok := c.runner.(conversationUploader); ok {
		return u
	}
	if b := c.Bridge(); b != nil {
		return b
	}
	return nil
}

// copyToJupyter puts the saved notebook next to analysis.ipynb in the conversation's JupyterLab
// folder, in the background; best effort (a failure is only logged), the newest content wins.
func (c *Conversation) copyToJupyter(data []byte) {
	u := c.uploader()
	if u == nil {
		return
	}
	c.copyMu.Lock()
	c.copyLatest = data
	c.copySeq++
	seq := c.copySeq
	c.copyMu.Unlock()
	c.copyWG.Add(1)
	go func() {
		defer c.copyWG.Done()
		c.uploadMu.Lock()
		defer c.uploadMu.Unlock()
		c.copyMu.Lock()
		if c.copyDone >= seq { // a newer one went up meanwhile
			c.copyMu.Unlock()
			return
		}
		data, upTo := c.copyLatest, c.copySeq
		c.copyMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), ConversationCopyTimeout)
		defer cancel()
		if err := u.PutConversation(ctx, data); err != nil {
			c.app.log.Info("The copy of the conversation could not be put into JupyterLab", slog.String("error", err.Error()))
			return
		}
		c.copyMu.Lock()
		c.copyDone = upTo
		c.copyMu.Unlock()
	}()
}
