// Package training records the built-in agent's conversations as teaching
// data and exports them as datasets for fine-tuning or preference training
// (port of training.py; no GUI).
//
// Opt-in (config training_data). The app writes one record per conversation to
// paths.TrainingDir(): messages incl. the system prompt, tool schemas, one event
// per code card with the user's Run/Edit/Reject decision, ratings, turn
// outcomes. Export curates the records and writes sft.jsonl, preference.jsonl,
// kto.jsonl, meta.jsonl and README.md. The files are the ones the Python app
// writes and reads (owner decision D6).
package training

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// RecordVersion is the "version" of a record file.
const RecordVersion = 1

// Decisions are the possible outcomes of a code card.
var Decisions = []string{"run", "edited", "rejected", "auto", "abandoned"}

// Splits are the dataset splits.
var Splits = []string{"train", "validation", "test"}

// CodeTools are the tools whose "code" argument is checked.
var CodeTools = []string{"execute_python", "execute_jupyter", "start_jupyter_job"}

const (
	// MaxErrorChars clips an event's error.
	MaxErrorChars = 500
	// MinRedactChars: shorter values are not redacted.
	MinRedactChars = 4
	// MinUserChars: shorter login names are not scrubbed.
	MinUserChars = 3
	// ExampleURL replaces the ELN's URL.
	ExampleURL = "https://eln.example.org"
	// EditedPrefix starts the note the app puts into the answer of an edited code card.
	EditedPrefix = "The user edited the code before running it. This code ran:\n```python\n"
	// LessonReminder is agent.LESSON_REMINDER (the agent package comes in G2; keep both in sync).
	LessonReminder = "An earlier snippet in this turn failed and this one worked. If the failure came from a " +
		"non-obvious behaviour of chemotion_api, a package, JupyterLab or this app (not a typo " +
		"or a wrong guess), record what works with save_lesson."
	// RanText and FailedText are agent.RAN_TEXT / FAILED_TEXT (same remark).
	RanText    = "The code ran successfully."
	FailedText = "The code failed:"
)

var mu sync.Mutex

// RecordingEnabled: teaching data is recorded for the built-in agent only, and
// only when switched on.
func RecordingEnabled(c config.Config) bool {
	if !c.TrainingData {
		return false
	}
	for _, cli := range config.CLIAgents {
		if c.Agent == cli {
			return false
		}
	}
	return true
}

// Event is one code card: what the model proposed and what the user decided.
type Event struct {
	CallID       string   `json:"call_id"`
	Tool         string   `json:"tool"`
	Target       string   `json:"target"`
	Purpose      string   `json:"purpose"`
	OriginalCode string   `json:"original_code"`
	ExecutedCode string   `json:"executed_code"`
	Decision     string   `json:"decision"`
	AutoMode     string   `json:"auto_mode"`
	RejectReason string   `json:"reject_reason"`
	OK           *bool    `json:"ok"`
	Error        string   `json:"error"`
	DurationS    *float64 `json:"duration_s"`
	At           float64  `json:"at"`
}

// Decision is the argument of Decide.
type Decision struct {
	Decision     string
	ExecutedCode string
	OK           *bool
	Error        string
	DurationS    *float64
	RejectReason string
	AutoMode     string
}

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// NewEvent is the event of a code card that has not been decided yet.
func NewEvent(callID, tool, target, purpose, originalCode string) *Event {
	return &Event{CallID: callID, Tool: tool, Target: target, Purpose: purpose, OriginalCode: originalCode,
		Decision: "abandoned", At: now()}
}

// Decide fills the event in place with the outcome of the card and returns it.
func Decide(e *Event, d Decision) (*Event, error) {
	known := false
	for _, name := range Decisions {
		known = known || name == d.Decision
	}
	if !known {
		return e, fmt.Errorf("unknown decision %s", pyRepr(d.Decision))
	}
	errText := d.Error
	if utf8.RuneCountInString(errText) > MaxErrorChars {
		errText = string([]rune(errText)[:MaxErrorChars])
	}
	e.Decision, e.ExecutedCode, e.OK, e.Error = d.Decision, d.ExecutedCode, d.OK, errText
	e.DurationS, e.RejectReason, e.AutoMode, e.At = d.DurationS, d.RejectReason, d.AutoMode, now()
	return e, nil
}

// pyRepr is repr() of a string, as far as these messages need it.
func pyRepr(s string) string {
	quote := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = `"`
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	if quote == "'" {
		s = strings.ReplaceAll(s, "'", `\'`)
	}
	return quote + s + quote
}

// --- the app's commit ---------------------------------------------------------

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}

// readHash is the commit that name (HEAD or a ref) names inside the git dir, or "".
func readHash(git, name string) string {
	raw, err := os.ReadFile(filepath.Join(git, name))
	if err != nil {
		return ""
	}
	head := pyStrip(string(raw))
	if !strings.HasPrefix(head, "ref: ") {
		return head
	}
	ref := head[5:]
	common := git
	if c, err := os.ReadFile(filepath.Join(git, "commondir")); err == nil {
		rel := pyStrip(string(c))
		if !filepath.IsAbs(rel) {
			rel = filepath.Join(git, rel)
		}
		common = resolve(rel)
	}
	for _, base := range []string{git, common} {
		if found := readHash(base, ref); found != "" {
			return found
		}
	}
	if packed, err := os.ReadFile(filepath.Join(common, "packed-refs")); err == nil {
		for _, line := range strings.Split(string(packed), "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.HasSuffix(line, " "+ref) {
				return strings.Fields(line)[0]
			}
		}
	}
	return ""
}

var fullHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// AppCommit is the short commit of the git checkout in root (read from .git,
// also a worktree's), or "".
func AppCommit(root string) string {
	git := filepath.Join(root, ".git")
	if info, err := os.Stat(git); err == nil && info.Mode().IsRegular() {
		raw, err := os.ReadFile(git)
		if err != nil {
			return ""
		}
		text := pyStrip(string(raw))
		if !strings.HasPrefix(text, "gitdir:") {
			return ""
		}
		dir := pyStrip(text[7:])
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		git = resolve(dir)
	}
	head := readHash(git, "HEAD")
	if fullHash.MatchString(head) {
		return head[:7]
	}
	return ""
}

// BuildCommit is the commit the binary was built from (go build's VCS stamp),
// 7 characters, or "".
func BuildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return s.Value[:7]
		}
	}
	return ""
}

// MetaInput is what ConversationMeta needs.
type MetaInput struct {
	Agent        string
	Model        string
	Models       []string
	AutoRun      string
	Jupyter      bool
	SystemPrompt string
	// Workspace is the assistant's workspace (chemotionapi tag and commit).
	Workspace string
	// AppCommit overrides BuildCommit().
	AppCommit string
}

// ConversationMeta is the "meta" of a record.
func ConversationMeta(in MetaInput) map[string]any {
	commit := in.AppCommit
	if commit == "" {
		commit = BuildCommit()
	}
	models := []string{}
	seen := map[string]bool{}
	for _, m := range in.Models {
		if m != "" && !seen[m] {
			seen[m] = true
			models = append(models, m)
		}
	}
	sum := sha256.Sum256([]byte(in.SystemPrompt))
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	return map[string]any{
		"app_commit": commit, "chemotionapi": apiversions.InstalledLabel(in.Workspace),
		"chemotionapi_commit": lessons.APICommit(in.Workspace),
		"teacher_model":       in.Model, "models": models, "agent": in.Agent, "auto_run": in.AutoRun,
		"jupyter": in.Jupyter, "system_prompt_sha256": hex.EncodeToString(sum[:]), "platform": platform,
	}
}

// --- records -----------------------------------------------------------------

// Turn is the outcome of the k-th user message: done, error or stopped.
type Turn struct {
	Outcome string  `json:"outcome"`
	At      float64 `json:"at"`
}

// Data is what Record writes and Load returns.
type Data struct {
	Version  int
	ID       string
	Created  float64
	Updated  float64
	Messages []any
	Tools    []any
	Events   map[string]*Event
	// Ratings maps an index into Messages to +1 or -1.
	Ratings map[int]int
	Turns   []Turn
	Meta    map[string]any
}

// ErrBadID is returned for an id that is not a plain file name.
var ErrBadID = errors.New("bad conversation id")

func recordPath(id string) (string, error) {
	if id == "" || filepath.Base(id) != id || strings.HasPrefix(id, ".") {
		return "", fmt.Errorf("%w %s", ErrBadID, pyRepr(id))
	}
	return filepath.Join(paths.TrainingDir(), id+".json"), nil
}

func readFile(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

type recordFile struct {
	Version  int               `json:"version"`
	ID       string            `json:"id"`
	Created  float64           `json:"created"`
	Updated  float64           `json:"updated"`
	Messages any               `json:"messages"`
	Tools    any               `json:"tools"`
	Events   map[string]*Event `json:"events"`
	Ratings  map[string]int    `json:"ratings"`
	Turns    []Turn            `json:"turns"`
	Meta     map[string]any    `json:"meta"`
}

// Record writes (replaces) the record of a conversation; "created" of an
// existing one is kept. d.Messages and d.Tools are any JSON-encodable lists.
func Record(id string, d Data) error {
	path, err := recordPath(id)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	created := now()
	if old := readFile(path); old != nil {
		if n, ok := old["created"].(json.Number); ok {
			if f, err := n.Float64(); err == nil && f != 0 {
				created = f
			}
		}
	}
	rec := recordFile{Version: RecordVersion, ID: id, Created: created, Updated: now(),
		Messages: orEmptyList(d.Messages), Tools: orEmptyList(d.Tools), Events: d.Events,
		Ratings: map[string]int{}, Turns: d.Turns, Meta: d.Meta}
	if rec.Events == nil {
		rec.Events = map[string]*Event{}
	}
	if rec.Turns == nil {
		rec.Turns = []Turn{}
	}
	if rec.Meta == nil {
		rec.Meta = map[string]any{}
	}
	for index, value := range d.Ratings {
		rec.Ratings[strconv.Itoa(index)] = value
	}
	return writePrivateJSON(path, rec)
}

// orEmptyList turns a nil list into [] (Python writes [] for an empty list).
func orEmptyList(v any) any {
	switch x := v.(type) {
	case nil:
		return []any{}
	case []any:
		if x == nil {
			return []any{}
		}
	case []map[string]any:
		if x == nil {
			return []any{}
		}
	}
	return v
}

// Load returns the record, or nil when it is missing or unreadable.
func Load(id string) *Data {
	path, err := recordPath(id)
	if err != nil {
		return nil
	}
	m := readFile(path)
	if m == nil {
		return nil
	}
	d := &Data{Ratings: map[int]int{}, Events: map[string]*Event{}}
	if n, ok := m["version"].(json.Number); ok {
		v, _ := n.Int64()
		d.Version = int(v)
	}
	d.ID, _ = m["id"].(string)
	d.Created = floatOf(m["created"])
	d.Updated = floatOf(m["updated"])
	d.Messages, _ = m["messages"].([]any)
	d.Tools, _ = m["tools"].([]any)
	d.Meta, _ = m["meta"].(map[string]any)
	if events, ok := m["events"].(map[string]any); ok {
		for key, value := range events {
			raw, err := json.Marshal(value)
			var e Event
			if err == nil && json.Unmarshal(raw, &e) == nil {
				d.Events[key] = &e
			}
		}
	}
	if ratings, ok := m["ratings"].(map[string]any); ok {
		for key, value := range ratings {
			index, err := strconv.Atoi(pyStrip(key))
			if err != nil {
				continue
			}
			if n, ok := ratingOf(value); ok {
				d.Ratings[index] = n
			}
		}
	}
	if turns, ok := m["turns"].([]any); ok {
		for _, t := range turns {
			if tm, ok := t.(map[string]any); ok {
				outcome, _ := tm["outcome"].(string)
				d.Turns = append(d.Turns, Turn{Outcome: outcome, At: floatOf(tm["at"])})
			}
		}
	}
	return d
}

func floatOf(v any) float64 {
	if n, ok := v.(json.Number); ok {
		f, _ := n.Float64()
		return f
	}
	return 0
}

// ratingOf: 1 or -1 (true counts as 1, like Python's True == 1).
func ratingOf(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err == nil && (f == 1 || f == -1) {
			return int(f), true
		}
	case bool:
		if x {
			return 1, true
		}
	}
	return 0, false
}

func files() []string {
	matches, err := filepath.Glob(filepath.Join(globEscape(paths.TrainingDir()), "*.json"))
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	return matches
}

func globEscape(dir string) string {
	r := strings.NewReplacer(`[`, `\[`, `*`, `\*`, `?`, `\?`)
	if filepath.Separator == '\\' {
		return dir
	}
	return r.Replace(dir)
}

// Count is the number of records.
func Count() int { return len(files()) }

// Clear deletes all records and returns how many.
func Clear() int {
	mu.Lock()
	defer mu.Unlock()
	removed := 0
	for _, path := range files() {
		if os.Remove(path) == nil {
			removed++
		}
	}
	if tmps, err := filepath.Glob(filepath.Join(globEscape(paths.TrainingDir()), "*.tmp")); err == nil {
		for _, path := range tmps {
			_ = os.Remove(path)
		}
	}
	return removed
}

func sortStrings(s []string) { sort.Strings(s) }
