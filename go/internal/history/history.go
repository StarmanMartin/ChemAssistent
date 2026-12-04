// Package history keeps the old conversations: one Jupyter notebook per conversation
// (<id>.ipynb, see package notebook) in paths.HistoryDir(). The app
// saves a conversation after every answer and when it closes; the prompt offers
// the newest ones to continue, the settings can delete them all. A
// conversation's exchange folder (files shared with JupyterLab) and its
// downloads folder go with it.
//
// G10 (owner decisions T27, T30): the files are notebooks; conversations saved as <id>.json by
// the Python app and the earlier Go versions are converted once on first use (the JSON files stay as
// they are, a marker file records that it was done). Mode 0600, written atomically.
package history

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// MaxConversations: older conversations are deleted when a new one is saved.
// A variable so that tests can lower it (history.MAX_CONVERSATIONS).
var MaxConversations = 200

// MaxTitleChars is MAX_TITLE_CHARS.
const MaxTitleChars = 80

// Entry is one line of the list of saved conversations.
type Entry struct {
	ID      string
	Title   string
	Updated float64
	Model   string
}

// Conversation is a loaded history file. Messages stay raw JSON: they belong
// to the agent, which marshals and parses them itself.
type Conversation struct {
	Title    string
	Model    string
	Created  float64
	Updated  float64
	Messages []json.RawMessage
	Roots    []string
	Agent    string
	Session  string
	// Cards are the records of the snippets that ran (or were rejected), Notes the chat lines that
	// are no messages; both come from the notebook's cells.
	Cards []notebook.Card
	Notes []notebook.Note
	Usage map[string]any
	// Subagents are the records of the conversation's subagents (G14).
	Subagents []notebook.SubagentRecord
}

// Extras are what a notebook holds besides the agent's messages.
type Extras struct {
	Cards []notebook.Card
	Notes []notebook.Note
	Usage map[string]any // token usage so far (agent.UsageTotal keys), nil = unknown
	// Subagents are the records of the subagents (G14); their cards are in Cards with Subagent set.
	Subagents []notebook.SubagentRecord
	// Setup (G15) are the values of the notebook's setup cell; nil keeps those of the existing file.
	Setup *notebook.Setup
}

// Extension of a conversation file, and the marker that says the old JSON files were converted.
const (
	Extension  = ".ipynb"
	legacyExt  = ".json"
	markerName = ".migrated-ipynb"
)

var (
	mu        sync.Mutex // one save/prune at a time within the process
	migrateMu sync.Mutex
)

// NewID is new_id(): "20260101-120000-a1b2c3".
func NewID() string {
	var raw [3]byte
	if _, err := rand.Read(raw[:]); err != nil {
		binaryFallback(raw[:])
	}
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(raw[:])
}

func binaryFallback(b []byte) {
	n := time.Now().UnixNano()
	for i := range b {
		b[i] = byte(n >> (8 * i))
	}
}

// name is Path(id).name: ids never leave the directory.
func name(id string) string {
	base := filepath.Base(id)
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

func path(id string) string {
	return filepath.Join(paths.HistoryDir(), name(id)+Extension)
}

func legacyPath(id string) string {
	return filepath.Join(paths.HistoryDir(), name(id)+legacyExt)
}

// Path is the notebook file of a conversation (it may not exist).
func Path(id string) string { return path(id) }

// ExchangeDir is the conversation's exchange folder (not created).
func ExchangeDir(id string) string { return filepath.Join(paths.ExchangeDir(), name(id)) }

// DownloadsDir is where the Details panel keeps files downloaded for "Open".
func DownloadsDir(id string) string { return filepath.Join(paths.DownloadsDir(), name(id)) }

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Save writes a conversation without cards (see SaveWith). `messages` is the agent's message list
// without the system prompt (anything json.Marshal turns into an array); `roots` are the
// attachments; `agent` is config.AGENTS' name, `session` a CLI agent's own session id.
func Save(id, title, model string, messages any, roots []string, agent, session string) error {
	_, err := SaveWith(id, title, model, messages, roots, agent, session, Extras{})
	return err
}

// SaveWith writes the conversation's notebook and returns its bytes (for the copy in JupyterLab). The
// created time of an existing file is kept.
func SaveWith(id, title, model string, messages any, roots []string, agent, session string, extras Extras) ([]byte, error) {
	mu.Lock()
	defer mu.Unlock()
	migrate()
	file := path(id)
	created := nowSeconds()
	setup := extras.Setup
	if old := readDoc(file); old != nil {
		if old.Created > 0 {
			created = old.Created
		}
		if setup == nil {
			setup = old.Setup
		}
	}
	var list []json.RawMessage
	if messages != nil {
		raw, err := json.Marshal(messages)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
	}
	doc := &notebook.Doc{ID: name(id), Title: shorten(strings.Join(strings.Fields(title), " ")), Model: model,
		Agent: agent, Session: session, Created: created, Updated: nowSeconds(), Roots: roots, Messages: list,
		Cards: extras.Cards, Notes: extras.Notes, Usage: extras.Usage, Subagents: extras.Subagents, Setup: setup}
	data, err := notebook.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := writePrivate(file, data); err != nil {
		return nil, err
	}
	return data, prune()
}

func shorten(title string) string {
	if utf8.RuneCountInString(title) <= MaxTitleChars {
		return title
	}
	return string([]rune(title)[:MaxTitleChars])
}

func readDoc(file string) *notebook.Doc {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	doc, err := notebook.Parse(raw)
	if err != nil {
		return nil
	}
	return doc
}

// Load returns the conversation, or nil when the file is missing or broken.
func Load(id string) *Conversation {
	migrate()
	doc := readDoc(path(id))
	if doc == nil {
		return nil
	}
	return &Conversation{Title: doc.Title, Model: doc.Model, Created: doc.Created, Updated: doc.Updated,
		Messages: orEmpty(doc.Messages), Roots: doc.Roots, Agent: doc.Agent, Session: doc.Session,
		Cards: doc.Cards, Notes: doc.Notes, Usage: doc.Usage, Subagents: doc.Subagents}
}

func orEmpty(m []json.RawMessage) []json.RawMessage {
	if m == nil {
		return []json.RawMessage{}
	}
	return m
}

// --- the one-time conversion of the JSON files ------------------------------------------------

// loadLegacy reads a conversation of the old JSON format (nil when it is broken or has no messages).
func loadLegacy(file string) *notebook.Doc {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil
	}
	var messages []json.RawMessage
	if !bytes.HasPrefix(bytes.TrimSpace(fields["messages"]), []byte("[")) || json.Unmarshal(fields["messages"], &messages) != nil {
		return nil
	}
	text := func(key string) string {
		var s string
		_ = json.Unmarshal(fields[key], &s)
		return s
	}
	number := func(key string) float64 {
		var f float64
		_ = json.Unmarshal(fields[key], &f)
		return f
	}
	doc := &notebook.Doc{ID: stem(file), Title: text("title"), Model: text("model"), Agent: text("agent"),
		Session: text("session"), Created: number("created"), Updated: number("updated"), Messages: messages, Legacy: true}
	_ = json.Unmarshal(fields["roots"], &doc.Roots)
	if doc.Agent == "" {
		doc.Agent = "api"
	}
	return doc
}

// migrate converts every <id>.json without a notebook into <id>.ipynb, once (the marker file
// records it). The JSON files stay untouched; a notebook's modification time is the JSON's, so the
// order of the list is kept. A file that cannot be read is skipped.
func migrate() {
	migrateMu.Lock()
	defer migrateMu.Unlock()
	dir := paths.HistoryDir()
	marker := filepath.Join(dir, markerName)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*"+legacyExt))
	for _, file := range matches {
		target := filepath.Join(dir, stem(file)+Extension)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		info, err := os.Stat(file)
		doc := loadLegacy(file)
		if err != nil || doc == nil {
			continue
		}
		data, err := notebook.Marshal(doc)
		if err != nil || writePrivate(target, data) != nil {
			continue
		}
		_ = os.Chtimes(target, info.ModTime(), info.ModTime())
	}
	_ = writePrivate(marker, []byte(time.Now().Format(time.RFC3339)+"\n"))
}

type listed struct {
	file string
	mod  time.Time
}

func files() []listed {
	migrate()
	return listFiles(Extension)
}

// listFiles lists the files with these extensions, newest first, without converting anything; an id
// found with an earlier extension hides the files of the later ones.
func listFiles(exts ...string) []listed {
	var result []listed
	seen := map[string]bool{}
	for _, ext := range exts {
		matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*"+ext))
		for _, file := range matches {
			if seen[stem(file)] {
				continue
			}
			if info, err := os.Stat(file); err == nil {
				seen[stem(file)] = true
				result = append(result, listed{file, info.ModTime()})
			}
		}
	}
	// Newest first; the id (it starts with the time) breaks ties.
	sort.Slice(result, func(i, j int) bool {
		if !result[i].mod.Equal(result[j].mod) {
			return result[i].mod.After(result[j].mod)
		}
		return result[i].file > result[j].file
	})
	return result
}

func stem(file string) string {
	base := filepath.Base(file)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// listMeta is what the list needs of a notebook (the rest of the file is skipped).
type listMeta struct {
	Metadata struct {
		Chemassistent *struct {
			Title   string  `json:"title"`
			Model   string  `json:"model"`
			Updated float64 `json:"updated"`
		} `json:"chemassistent"`
	} `json:"metadata"`
}

// Entries lists the saved conversations, newest first; limit <= 0 = all.
func Entries(limit int) []Entry {
	found := files()
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	result := []Entry{}
	for _, item := range found {
		raw, err := os.ReadFile(item.file)
		if err != nil {
			continue
		}
		var data listMeta
		if json.Unmarshal(raw, &data) != nil || data.Metadata.Chemassistent == nil {
			continue
		}
		m := data.Metadata.Chemassistent
		title := m.Title
		if title == "" {
			title = "Untitled"
		}
		updated := float64(item.mod.UnixNano()) / 1e9
		if m.Updated != 0 {
			updated = m.Updated
		}
		result = append(result, Entry{stem(item.file), title, updated, m.Model})
	}
	return result
}

// SavedIDs are the ids of the saved conversations, newest first, read only: the notebooks and the old
// JSON files not converted yet (nothing is converted or written; the self-test's --check-data report).
func SavedIDs() []string {
	var ids []string
	for _, item := range listFiles(Extension, legacyExt) {
		ids = append(ids, stem(item.file))
	}
	return ids
}

// Count is the number of saved conversations.
func Count() int {
	migrate()
	matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*"+Extension))
	return len(matches)
}

// DropUnsavedDownloads removes the downloads of a conversation that was never
// saved (e.g. an empty one only browsed in the Explorer).
func DropUnsavedDownloads(id string) {
	if _, err := os.Stat(path(id)); err != nil {
		_ = os.RemoveAll(DownloadsDir(id))
	}
}

// remove deletes a conversation with its exchange and downloads folders, and the old JSON file of the
// same id (an explicit delete is meant to leave nothing of it).
func remove(file string) {
	_ = os.Remove(file)
	id := stem(file)
	_ = os.Remove(legacyPath(id))
	_ = os.RemoveAll(ExchangeDir(id))
	_ = os.RemoveAll(DownloadsDir(id))
}

// Delete removes a conversation with its exchange and downloads folders.
func Delete(id string) {
	mu.Lock()
	defer mu.Unlock()
	remove(path(id))
}

// Clear deletes every saved conversation (also the old JSON files) and returns how many there were.
func Clear() int {
	mu.Lock()
	defer mu.Unlock()
	migrate()
	matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*"+Extension))
	for _, file := range matches {
		remove(file)
	}
	old, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*"+legacyExt))
	for _, file := range old {
		_ = os.Remove(file)
	}
	// Also the folders of conversations that were never saved.
	_ = os.RemoveAll(paths.ExchangeDir())
	_ = os.RemoveAll(paths.DownloadsDir())
	return len(matches)
}

func prune() error {
	found := files()
	if len(found) > MaxConversations {
		for _, item := range found[MaxConversations:] {
			remove(item.file)
		}
	}
	return nil
}

// Age is “5 min ago”, “yesterday”, “3 Oct”, ...
func Age(timestamp float64) string { return AgeAt(timestamp, time.Now()) }

// AgeAt is Age for a given "now".
func AgeAt(timestamp float64, now time.Time) string {
	seconds, frac := math.Modf(timestamp)
	then := time.Unix(int64(seconds), int64(frac*1e9)).In(now.Location())
	diff := now.Sub(then).Seconds()
	switch {
	case diff < 60:
		return "just now"
	case diff < 3600:
		return strconv.Itoa(int(diff/60)) + " min ago"
	}
	sameDay := func(a, b time.Time) bool {
		ay, am, ad := a.Date()
		by, bm, bd := b.Date()
		return ay == by && am == bm && ad == bd
	}
	switch {
	case sameDay(then, now):
		return then.Format("15:04")
	case diff < 2*86400 && sameDay(then.Add(24*time.Hour), now):
		return "yesterday"
	case then.Year() == now.Year():
		return then.Format("02 Jan")
	}
	return then.Format("02 Jan 2006")
}

// writePrivate writes a file created 0600 from the start, atomically through a .tmp file.
func writePrivate(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return paths.Replace(tmp, file)
}
