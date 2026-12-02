// Package lessons is the shared lessons file (port of lessons.py, standard
// library only): one Markdown file for all conversations. When the agent fixed
// a snippet that failed because of a non-obvious behaviour of chemotion_api, a
// package, JupyterLab or the app, it records what works with its save_lesson
// tool; every new conversation gets the lessons in its system prompt.
//
// The file (paths.LessonsFile()) is plain Markdown, one entry per
// `## <key>` heading, and is shared with the Python app (D6):
//
//	## sample-save-needs-collection
//	*2026-10-25 · chemotion_api · chemotionapi a1b2c3d*
//
//	What fails and what works instead.
//
// Text before the first heading is kept as it is, so a hand edit never gets lost.
// Lengths are counted in characters (runes), like Python's len().
package lessons

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// MaxLessonsChars: the whole file goes into every system prompt, so it is kept
// small; the oldest entries are dropped when a new one would exceed it. A
// variable so that tests can lower it.
var MaxLessonsChars = 6000

// MaxLessonChars is the limit of one lesson's text.
const MaxLessonChars = 600

// Topics are the allowed topics.
var Topics = []string{"chemotion_api", "jupyter", "package", "app", "other"}

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,59}$`)

// Today gives the date of an entry; tests replace it.
var Today = func() string { return time.Now().Format("2006-01-02") }

var lock sync.Mutex

// Entry is one lesson: its key and its whole text including the heading.
type Entry struct {
	Key   string
	Block string
}

func chars(s string) int { return utf8.RuneCountInString(s) }

// APICommit is the chemotionapi commit of a workspace (7 characters), or "";
// it reads <workspace>/chemotionapi/.git without git.
func APICommit(workspace string) string {
	if workspace == "" {
		return ""
	}
	git := filepath.Join(workspace, "chemotionapi", ".git")
	raw, err := os.ReadFile(filepath.Join(git, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(raw))
	if strings.HasPrefix(head, "ref: ") {
		ref := head[5:]
		if data, err := os.ReadFile(filepath.Join(git, filepath.FromSlash(ref))); err == nil {
			head = strings.TrimSpace(string(data))
		} else if packed, err := os.ReadFile(filepath.Join(git, "packed-refs")); err == nil { // packed refs
			for _, line := range strings.Split(string(packed), "\n") {
				line = strings.TrimRight(line, "\r")
				if strings.HasSuffix(line, " "+ref) {
					head = strings.Fields(line)[0]
					break
				}
			}
		} else {
			return ""
		}
	}
	if len(head) == 40 && regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(head) {
		return head[:7]
	}
	return ""
}

// ReadText is the file's text ("" when missing); line ends are \n like
// Python's universal newlines.
func ReadText() string {
	raw, err := os.ReadFile(paths.LessonsFile())
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
}

// WriteText atomically writes the file, readable only by the user (also for
// the settings' "Lessons" tab).
func WriteText(text string) error {
	file := paths.LessonsFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	content := ""
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		content = trimmed + "\n"
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return paths.Replace(tmp, file)
}

// Parse splits the text into what stands before the first entry and the
// entries (`Block` is the entry's whole text including its heading).
func Parse(text string) (string, []Entry) {
	var starts []int
	if strings.HasPrefix(text, "## ") {
		starts = append(starts, 0)
	}
	for i := 0; ; {
		j := strings.Index(text[i:], "\n## ")
		if j < 0 {
			break
		}
		starts = append(starts, i+j+1)
		i += j + 1
	}
	head := text
	if len(starts) > 0 {
		head = text[:starts[0]]
	}
	var entries []Entry
	for n, start := range starts {
		end := len(text)
		if n+1 < len(starts) {
			end = starts[n+1]
		}
		part := text[start:end]
		line, _, _ := strings.Cut(part[3:], "\n")
		entries = append(entries, Entry{strings.TrimSpace(line), strings.TrimSpace(part)})
	}
	return strings.TrimSpace(head), entries
}

// Render is the inverse of Parse.
func Render(head string, entries []Entry) string {
	var parts []string
	if head != "" {
		parts = append(parts, head)
	}
	for _, entry := range entries {
		parts = append(parts, entry.Block)
	}
	return strings.Join(parts, "\n\n")
}

// SaveLesson adds or replaces (same key) a lesson and returns the answer for
// the agent. `workspace` is the assistant's workspace (for the commit in the
// entry); a write error is returned as the answer's text too, like the
// Python tool would raise.
func SaveLesson(workspace, key, topic, text string) (string, error) {
	key = strings.ToLower(strings.TrimSpace(key))
	text = strings.TrimSpace(text)
	switch {
	case !keyPattern.MatchString(key):
		return "Not saved: `key` must be a short slug (lowercase letters, digits, dashes), e.g. sample-save-order.", nil
	case !contains(Topics, topic):
		return "Not saved: `topic` must be one of " + strings.Join(Topics, ", ") + ".", nil
	case text == "":
		return "Not saved: `text` is empty.", nil
	case chars(text) > MaxLessonChars:
		return fmt.Sprintf("Not saved: `text` has %d characters, at most %d. Shorten it.", chars(text), MaxLessonChars), nil
	case strings.Contains("\n"+text, "\n## "):
		return "Not saved: `text` must not contain `## ` headings.", nil
	}
	meta := []string{Today(), topic}
	if commit := APICommit(workspace); commit != "" {
		meta = append(meta, "chemotionapi "+commit)
	}
	block := fmt.Sprintf("## %s\n*%s*\n\n%s", key, strings.Join(meta, " · "), text)

	lock.Lock()
	defer lock.Unlock()
	head, entries := Parse(ReadText())
	replaced := false
	kept := entries[:0:0]
	for _, entry := range entries {
		if entry.Key == key {
			replaced = true
		} else {
			kept = append(kept, entry)
		}
	}
	entries = append(kept, Entry{key, block})
	var dropped []string
	for chars(Render(head, entries)) > MaxLessonsChars && len(entries) > 1 {
		dropped = append(dropped, entries[0].Key)
		entries = entries[1:]
	}
	if err := WriteText(Render(head, entries)); err != nil {
		return "", err
	}
	verb := "saved"
	if replaced {
		verb = "replaced"
	}
	answer := fmt.Sprintf("Lesson %s %s; later conversations will see it.", key, verb)
	if len(dropped) > 0 {
		answer += " The file was full: dropped the oldest lesson(s) " + strings.Join(dropped, ", ") + "."
	}
	return answer, nil
}

// RemoveLesson deletes a lesson by key and returns the answer for the agent.
func RemoveLesson(key string) (string, error) {
	key = strings.ToLower(strings.TrimSpace(key))
	lock.Lock()
	defer lock.Unlock()
	head, entries := Parse(ReadText())
	var kept []Entry
	for _, entry := range entries {
		if entry.Key != key {
			kept = append(kept, entry)
		}
	}
	if len(kept) == len(entries) {
		return "There is no lesson " + key + ".", nil
	}
	if err := WriteText(Render(head, kept)); err != nil {
		return "", err
	}
	return "Lesson " + key + " removed.", nil
}

// PromptSection is the lessons for the system prompt, or "" without any.
func PromptSection() string {
	text := strings.TrimSpace(ReadText())
	if text == "" {
		return ""
	}
	if chars(text) > MaxLessonsChars { // edited by hand beyond the cap
		runes := []rune(text)
		text = string(runes[len(runes)-MaxLessonsChars:])
	}
	return text
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
