package training

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)

// Dirs are the folders whose paths an export replaces. An empty one is not used.
type Dirs struct {
	State, Workspace, Skills, Home string
}

type rule struct {
	literal string         // for the duplicate check (the pattern's text), "" if none
	re      *regexp.Regexp // nil for a word rule
	word    string         // a login name: replaced only as a whole word
	repl    string
	counted bool
}

// Scrubber holds the replacement rules of one export (longest first) and
// their counts.
type Scrubber struct {
	Replacements int
	// Redacted counts the replaced secrets (no "secret" in these names: CodeQL's clear-text-storage rule matches them).
	Redacted int
	rules    []rule
}

// NewScrubber builds the rules: secrets (redact), the ELN URL and user from
// private ("url", "user"), the app's folders, the login, e-mail addresses.
func NewScrubber(private map[string]string, redact []string, dirs Dirs) *Scrubber {
	s := &Scrubber{}
	uniq := map[string]bool{}
	var values []string
	for _, v := range redact {
		if v != "" && utf8.RuneCountInString(v) >= MinRedactChars && !uniq[v] {
			uniq[v] = true
			values = append(values, v)
		}
	}
	sort.SliceStable(values, func(i, j int) bool {
		return utf8.RuneCountInString(values[i]) > utf8.RuneCountInString(values[j])
	})
	for _, v := range values {
		s.rules = append(s.rules, rule{literal: v, re: regexp.MustCompile(regexp.QuoteMeta(v)), repl: "<secret>", counted: true})
	}
	url := strings.TrimRight(pyStrip(private["url"]), "/")
	if url != "" {
		bare := regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`).ReplaceAllString(url, "")
		for _, p := range [][2]string{{url, ExampleURL}, {bare, strings.SplitN(ExampleURL, "://", 2)[1]}} {
			text := p[0]
			if text == "" {
				continue
			}
			dup := false
			for _, r := range s.rules {
				dup = dup || r.literal == text
			}
			if !dup {
				s.rules = append(s.rules, rule{literal: text, re: regexp.MustCompile(`(?i)` + regexp.QuoteMeta(text)), repl: p[1]})
			}
		}
	}
	home := dirs.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	list := []struct{ path, repl string }{{dirs.State, "<state>"}, {dirs.Workspace, "<workspace>"}, {dirs.Skills, "<skills>"}, {home, "~"}}
	sort.SliceStable(list, func(i, j int) bool {
		return utf8.RuneCountInString(list[i].path) > utf8.RuneCountInString(list[j].path)
	})
	for _, item := range list {
		if utf8.RuneCountInString(item.path) > 1 {
			s.rules = append(s.rules, rule{re: pathPattern(item.path), repl: item.repl})
		}
	}
	if user := pyStrip(private["user"]); utf8.RuneCountInString(user) >= MinUserChars {
		s.rules = append(s.rules, rule{word: user, repl: "<user>"})
	}
	s.rules = append(s.rules, rule{re: emailPattern, repl: "<email>"})
	return s
}

// pathPattern matches a folder as text. A Windows path (with "\") is also
// matched with "/" as separator and without regard to case, as Windows reads
// it: models and users often write C:/Users/… (Python's export only matches
// the exact form; a deviation on purpose, it leaks less).
func pathPattern(path string) *regexp.Regexp {
	if !strings.Contains(path, `\`) {
		return regexp.MustCompile(regexp.QuoteMeta(path))
	}
	parts := strings.Split(path, `\`)
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}
	// [\\/]+: a separator may be doubled, as in JSON text (tool-call arguments
	// and results): C:\\Users\\x.
	return regexp.MustCompile(`(?i)` + strings.Join(parts, `[\\/]+`))
}

func isWordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

// replaceWord replaces word where no word character touches it.
func replaceWord(value, word, repl string) (string, int) {
	var out strings.Builder
	n, pos := 0, 0
	for from := 0; from <= len(value); {
		i := strings.Index(value[from:], word)
		if i < 0 {
			break
		}
		i += from
		end := i + len(word)
		before, _ := utf8.DecodeLastRuneInString(value[:i])
		after, _ := utf8.DecodeRuneInString(value[end:])
		if (i > 0 && isWordRune(before)) || (end < len(value) && isWordRune(after)) {
			from = i + 1
			continue
		}
		out.WriteString(value[pos:i])
		out.WriteString(repl)
		pos, from = end, end
		n++
	}
	out.WriteString(value[pos:])
	return out.String(), n
}

// Text applies every rule to one string.
func (s *Scrubber) Text(value string) string {
	for _, r := range s.rules {
		var n int
		if r.re == nil {
			value, n = replaceWord(value, r.word, r.repl)
		} else {
			n = len(r.re.FindAllStringIndex(value, -1))
			if n > 0 {
				value = r.re.ReplaceAllLiteralString(value, r.repl)
			}
		}
		if n > 0 {
			s.Replacements += n
			if r.counted {
				s.Redacted += n
			}
		}
	}
	return value
}

// Scrub returns value with every string (not the dict keys) scrubbed,
// recursively; a new object.
func Scrub(value any, s *Scrubber) any {
	switch x := value.(type) {
	case string:
		return s.Text(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = Scrub(item, s)
		}
		return out
	case []map[string]any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = Scrub(item, s)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = Scrub(item, s)
		}
		return out
	}
	return value
}
