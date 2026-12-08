package agent

import (
	"encoding/json"
	"unicode/utf8"
)

// ContextBreakdown says what a request carried, as character counts (runes) per
// part: system, tools (the JSON of req.Tools), user, assistant (text, tool calls
// and reasoning_content), tool_results; "images" is the number of image parts.
// It is stored as "context" in the request's usage entry.
func ContextBreakdown(req Request) map[string]any {
	var system, user, assistant, results, images int
	for _, m := range req.Messages {
		role, _ := m["role"].(string)
		text, n := contentChars(m["content"])
		images += n
		switch role {
		case "system":
			system += text
		case "user":
			user += text
		case "assistant":
			assistant += text + toolCallChars(m["tool_calls"])
			if s, ok := m["reasoning_content"].(string); ok {
				assistant += utf8.RuneCountInString(s)
			}
		case "tool":
			results += text
		}
	}
	tools := 0
	if len(req.Tools) > 0 {
		if b, err := json.Marshal(req.Tools); err == nil {
			tools = utf8.RuneCount(b)
		}
	}
	return map[string]any{"system": system, "tools": tools, "user": user,
		"assistant": assistant, "tool_results": results, "images": images}
}

// contentChars counts a message's text characters and its image parts; content
// is a string or a list of parts ({"type": "text", "text": …}, image_url, …).
func contentChars(content any) (chars, images int) {
	switch c := content.(type) {
	case string:
		return utf8.RuneCountInString(c), 0
	case []Message:
		for _, p := range c {
			n, i := partChars(p)
			chars, images = chars+n, images+i
		}
	case []any:
		for _, v := range c {
			if p, ok := v.(map[string]any); ok {
				n, i := partChars(p)
				chars, images = chars+n, images+i
			}
		}
	}
	return chars, images
}

func partChars(p map[string]any) (chars, images int) {
	switch p["type"] {
	case "text":
		s, _ := p["text"].(string)
		return utf8.RuneCountInString(s), 0
	case "image_url", "image":
		return 0, 1
	}
	return 0, 0
}

// toolCallChars counts the function name and arguments of an assistant
// message's tool calls.
func toolCallChars(calls any) int {
	total := 0
	add := func(call map[string]any) {
		fn, _ := call["function"].(map[string]any)
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)
		total += utf8.RuneCountInString(name) + utf8.RuneCountInString(args)
	}
	switch c := calls.(type) {
	case []Message:
		for _, call := range c {
			add(call)
		}
	case []any:
		for _, v := range c {
			if call, ok := v.(map[string]any); ok {
				add(call)
			}
		}
	}
	return total
}
