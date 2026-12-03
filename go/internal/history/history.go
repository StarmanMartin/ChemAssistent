// Package history keeps the old conversations: one JSON file per conversation
// in paths.HistoryDir() (port of history.py, standard library only). The app
// saves a conversation after every answer and when it closes; the prompt offers
// the newest ones to continue, the settings can delete them all. A
// conversation's exchange folder (files shared with JupyterLab) and its
// downloads folder go with it.
//
// The file format is the Python app's (owner decision D6): a JSON object with
// title, model, created, updated (Unix seconds as floats), messages, roots,
// agent, session, indented by 2 and ending in a newline, mode 0600.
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
}

var mu sync.Mutex // one save/prune at a time within the process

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
	return filepath.Join(paths.HistoryDir(), name(id)+".json")
}

// ExchangeDir is the conversation's exchange folder (not created).
func ExchangeDir(id string) string { return filepath.Join(paths.ExchangeDir(), name(id)) }

// DownloadsDir is where the Details panel keeps files downloaded for "Open".
func DownloadsDir(id string) string { return filepath.Join(paths.DownloadsDir(), name(id)) }

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Save writes a conversation. `messages` is the agent's message list without
// the system prompt (anything json.Marshal turns into an array); `roots` are
// the attachments; `agent` is config.AGENTS' name, `session` a CLI agent's own
// session id. The created time of an existing file is kept.
func Save(id, title, model string, messages any, roots []string, agent, session string) error {
	mu.Lock()
	defer mu.Unlock()
	file := path(id)
	created := nowSeconds()
	if raw, err := os.ReadFile(file); err == nil {
		var old map[string]json.RawMessage
		if json.Unmarshal(raw, &old) == nil {
			var value float64
			if json.Unmarshal(old["created"], &value) == nil {
				created = value
			}
		}
	}
	if messages == nil {
		messages = []any{}
	}
	if roots == nil {
		roots = []string{}
	}
	data := struct {
		Title    string   `json:"title"`
		Model    string   `json:"model"`
		Created  float64  `json:"created"`
		Updated  float64  `json:"updated"`
		Messages any      `json:"messages"`
		Roots    []string `json:"roots"`
		Agent    string   `json:"agent"`
		Session  string   `json:"session"`
	}{shorten(strings.Join(strings.Fields(title), " ")), model, created, nowSeconds(), messages, roots, agent, session}
	if err := writePrivateJSON(file, data); err != nil {
		return err
	}
	return prune()
}

func shorten(title string) string {
	if utf8.RuneCountInString(title) <= MaxTitleChars {
		return title
	}
	return string([]rune(title)[:MaxTitleChars])
}

// Load returns the conversation, or nil when the file is missing, broken or
// has no message list.
func Load(id string) *Conversation {
	raw, err := os.ReadFile(path(id))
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
	c := &Conversation{Messages: messages}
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
	c.Title, c.Model, c.Agent, c.Session = text("title"), text("model"), text("agent"), text("session")
	c.Created, c.Updated = number("created"), number("updated")
	_ = json.Unmarshal(fields["roots"], &c.Roots)
	if c.Agent == "" {
		c.Agent = "api"
	}
	return c
}

type listed struct {
	file string
	mod  time.Time
}

func files() []listed {
	matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*.json"))
	var result []listed
	for _, file := range matches {
		if info, err := os.Stat(file); err == nil {
			result = append(result, listed{file, info.ModTime()})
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
		var data map[string]any
		if json.Unmarshal(raw, &data) != nil || data == nil {
			continue
		}
		title, _ := data["title"].(string)
		if title == "" {
			title = "Untitled"
		}
		updated := float64(item.mod.UnixNano()) / 1e9
		if value, ok := data["updated"].(float64); ok && value != 0 {
			updated = value
		}
		model, _ := data["model"].(string)
		result = append(result, Entry{stem(item.file), title, updated, model})
	}
	return result
}

// Count is the number of saved conversations.
func Count() int {
	matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*.json"))
	return len(matches)
}

// DropUnsavedDownloads removes the downloads of a conversation that was never
// saved (e.g. an empty one only browsed in the Explorer).
func DropUnsavedDownloads(id string) {
	if _, err := os.Stat(path(id)); err != nil {
		_ = os.RemoveAll(DownloadsDir(id))
	}
}

func remove(file string) {
	_ = os.Remove(file)
	id := stem(file)
	_ = os.RemoveAll(ExchangeDir(id))
	_ = os.RemoveAll(DownloadsDir(id))
}

// Delete removes a conversation with its exchange and downloads folders.
func Delete(id string) {
	mu.Lock()
	defer mu.Unlock()
	remove(path(id))
}

// Clear deletes every saved conversation and returns how many there were.
func Clear() int {
	mu.Lock()
	defer mu.Unlock()
	matches, _ := filepath.Glob(filepath.Join(paths.HistoryDir(), "*.json"))
	for _, file := range matches {
		remove(file)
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

// writePrivateJSON is config.write_private_json: indent 2, trailing newline,
// created 0600 from the start, atomic through a .tmp file.
func writePrivateJSON(file string, data any) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil { // Encode ends with a newline
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return paths.Replace(tmp, file)
}
