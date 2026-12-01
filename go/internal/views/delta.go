package views

import (
	"strconv"
	"strings"
)

// Links with another scheme are shown as plain text.
var linkSchemes = []string{"http://", "https://", "mailto:"}

var inlineTags = []struct{ key, tag string }{
	{"bold", "b"}, {"italic", "i"}, {"underline", "u"}, {"strike", "s"}, {"code", "tt"},
}

// loadsLoose is json.loads(text, strict=False): control characters inside
// strings are allowed.
func loadsLoose(text string) (any, bool) {
	var b strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case c == '"':
			inString = !inString
		case inString && c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[c>>4])
			b.WriteByte("0123456789abcdef"[c&15])
			continue
		}
		b.WriteByte(c)
	}
	value, err := ParseJSONValue([]byte(b.String()))
	return value, err == nil
}

func looksLikeDelta(text string) bool {
	return strings.HasPrefix(pyLstrip(text), "{") && strings.Contains(text, `"ops"`)
}

// DeltaText is the plain text of a Quill delta ({"ops": [{"insert": ...}]}, also
// as JSON text) or of a string; embeds are left out, line breaks stay.
func DeltaText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		if !looksLikeDelta(text) {
			return pyStrip(text)
		}
		loaded, ok := loadsLoose(text)
		if !ok {
			return pyStrip(text)
		}
		value = loaded
	}
	if object, ok := value.(map[string]any); ok {
		if ops, has := object["ops"]; has {
			value = ops
		} else {
			value = object["insert"]
		}
	}
	if text, ok := value.(string); ok {
		return pyStrip(text)
	}
	if ops, ok := value.([]any); ok {
		var b strings.Builder
		for _, op := range ops {
			insert := op
			if object, ok := op.(map[string]any); ok {
				insert = object["insert"]
			}
			if text, ok := insert.(string); ok {
				b.WriteString(text)
			}
		}
		return pyStrip(b.String())
	}
	return ""
}

// escapeText is html.escape(text, quote=False); quote also escapes " and '.
func escapeText(text string, quote bool) string {
	text = strings.ReplaceAll(text, "&", "&amp;")
	text = strings.ReplaceAll(text, "<", "&lt;")
	text = strings.ReplaceAll(text, ">", "&gt;")
	if quote {
		text = strings.ReplaceAll(text, `"`, "&quot;")
		text = strings.ReplaceAll(text, "'", "&#x27;")
	}
	return text
}

func spanMarkup(chunk string, attributes map[string]any) string {
	out := escapeText(chunk, false)
	if out == "" {
		return ""
	}
	var opened, closed []string
	for _, entry := range inlineTags {
		if truthy(attributes[entry.key]) {
			opened = append(opened, "<"+entry.tag+">")
			closed = append(closed, "</"+entry.tag+">")
		}
	}
	if script, ok := attributes["script"].(string); ok && (script == "sub" || script == "super") {
		tag := "sup"
		if script == "sub" {
			tag = "sub"
		}
		opened = append(opened, "<"+tag+">")
		closed = append(closed, "</"+tag+">")
	}
	if link, ok := attributes["link"].(string); ok {
		stripped := pyStrip(link)
		lower := strings.ToLower(stripped)
		for _, scheme := range linkSchemes {
			if strings.HasPrefix(lower, scheme) {
				opened = append(opened, `<a href="`+escapeText(stripped, true)+`">`)
				closed = append(closed, "</a>")
				break
			}
		}
	}
	var b strings.Builder
	for _, tag := range opened {
		b.WriteString(tag)
	}
	b.WriteString(out)
	for i := len(closed) - 1; i >= 0; i-- {
		b.WriteString(closed[i])
	}
	return b.String()
}

// deltaOps is the ops list of a delta / JSON text of one; ok false for a plain string.
func deltaOps(value any) ([]any, bool) {
	if text, ok := value.(string); ok {
		if !looksLikeDelta(pyLstrip(text)) {
			return nil, false
		}
		loaded, ok := loadsLoose(text)
		if !ok {
			return nil, false
		}
		value = loaded
	}
	if object, ok := value.(map[string]any); ok {
		value = object["ops"]
	}
	ops, ok := value.([]any)
	return ops, ok
}

type deltaLine struct {
	body       string
	attributes map[string]any
}

// DeltaMarkup is the Pango markup of a Quill delta (also as JSON text) or of a
// plain string, everything escaped. Paragraphs are lines, headers bold lines,
// lists get "• " / "1. " (indented by `indent`); bold, italic, underline,
// strike, sub/superscript, code and http(s)/mailto links are tags; embeds are
// left out; empty lines at the start and end are dropped.
func DeltaMarkup(value any) string {
	if value == nil {
		return ""
	}
	if _, isBool := value.(bool); isBool {
		return ""
	}
	ops, ok := deltaOps(value)
	if !ok {
		switch value.(type) {
		case map[string]any, []any:
			return ""
		}
		return escapeText(pyStrip(str(value)), false)
	}
	var lines []deltaLine
	current := ""
	for _, op := range ops {
		insert := op
		var attributes map[string]any
		if object, ok := op.(map[string]any); ok {
			insert = object["insert"]
			attributes = dict(object["attributes"])
		}
		text, ok := insert.(string)
		if !ok {
			continue // an embed
		}
		parts := strings.Split(text, "\n")
		for index, part := range parts {
			current += spanMarkup(part, attributes)
			if index < len(parts)-1 { // a line ends: its attributes are on this "\n"
				lines = append(lines, deltaLine{current, attributes})
				current = ""
			}
		}
	}
	if current != "" {
		lines = append(lines, deltaLine{current, nil})
	}
	var out []string
	counters := map[int64]int{}
	for _, line := range lines {
		body, attributes := line.body, line.attributes
		listKind := attributes["list"]
		indent := int64(0)
		if n, ok := intValue(attributes["indent"]); ok {
			indent = n
		}
		if truthy(listKind) {
			for level := range counters {
				if level > indent {
					delete(counters, level)
				}
			}
			marker := "• "
			if eqStr(listKind, "ordered") {
				counters[indent]++
				marker = strconv.Itoa(counters[indent]) + ". "
			}
			pad := ""
			if indent > 1000 {
				indent = 1000 // Python would need memory for more
			}
			if indent > 0 {
				pad = strings.Repeat("    ", int(indent))
			}
			body = pad + marker + body
		} else {
			counters = map[int64]int{}
			if truthy(attributes["header"]) && body != "" {
				body = "<b>" + body + "</b>"
			}
		}
		out = append(out, body)
	}
	for len(out) > 0 && pyStrip(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	for len(out) > 0 && pyStrip(out[0]) == "" {
		out = out[1:]
	}
	return strings.Join(out, "\n")
}
