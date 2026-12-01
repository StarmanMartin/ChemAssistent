package training

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// skip is a record that is not used; the message is the reason.
type skip string

// bad is a record whose content is malformed in a way the Go types cannot
// follow; the export counts it as "error" (Python: any exception).
type bad struct{ what string }

type msg = map[string]any

var editedPattern = regexp.MustCompile("(?s)The user edited the code before running it\\. This code ran:\n```python\n.*?\n```(?:\n\n)?")

func mustMap(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		panic(bad{fmt.Sprintf("not an object: %T", v)})
	}
	return m
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func stripPrivate(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if !strings.HasPrefix(k, "_") {
				out[k] = stripPrivate(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = stripPrivate(item)
		}
		return out
	}
	return v
}

// pyStr is str(value) for the JSON values a message can hold.
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		return x.String()
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

// textOf is _text(content).
func textOf(content any) string {
	switch x := content.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, p := range x {
			if m, ok := p.(map[string]any); ok {
				switch t := m["text"].(type) {
				case nil:
					parts[i] = ""
				case string:
					parts[i] = t
				default:
					panic(bad{"text part is not a string"})
				}
			} else {
				parts[i] = pyStr(p)
			}
		}
		return strings.Join(parts, "\n")
	}
	return pyStr(content)
}

func clean(m msg, includeReasoning bool) msg {
	out := stripPrivate(deepCopy(m)).(map[string]any)
	if !includeReasoning {
		delete(out, "reasoning_content")
	}
	if out["role"] == "tool" {
		if content, ok := out["content"].(string); ok {
			content = strings.ReplaceAll(content, "\n\n"+LessonReminder, "")
			content = strings.ReplaceAll(content, LessonReminder, "")
			out["content"] = pyRStrip(content)
		}
	}
	return out
}

// arguments is the tool call's arguments as a dict; ok is false when they are not a JSON object.
func arguments(call msg) (map[string]any, bool) {
	fn, _ := call["function"].(map[string]any)
	switch raw := fn["arguments"].(type) {
	case map[string]any:
		return raw, true
	case string:
		v, err := decodeJSON([]byte(raw))
		if err != nil {
			return nil, false
		}
		m, ok := v.(map[string]any)
		return m, ok
	}
	return nil, false
}

func toolName(call msg) string {
	fn, _ := call["function"].(map[string]any)
	return str(fn["name"])
}

// withCode is a copy of the call with arguments.code = code.
func withCode(call msg, code string) msg {
	out := deepCopy(call).(map[string]any)
	args, ok := arguments(out)
	if !ok {
		return out
	}
	if _, has := args["code"]; !has {
		return out
	}
	fn := out["function"].(map[string]any)
	if raw, isString := fn["arguments"].(string); isString {
		if v, err := parseOrdered(raw); err == nil {
			if o, ok := v.(*object); ok {
				o.set("code", code)
				fn["arguments"] = pyDumps(o)
				return out
			}
		}
	}
	args["code"] = code
	fn["arguments"] = pyDumps(args)
	return out
}

func only(m msg, call msg) msg {
	out := make(msg, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out["tool_calls"] = []any{call}
	return out
}

func stripEditNote(content, code string) string {
	exact := EditedPrefix + code + "\n```"
	if strings.Contains(content, exact) {
		content = strings.Replace(content, exact, "", 1)
		return strings.TrimPrefix(content, "\n\n")
	}
	loc := editedPattern.FindStringIndex(content)
	if loc == nil {
		return content
	}
	return content[:loc[0]] + content[loc[1]:]
}

// status: "bad" (rejected or failed), "good" (ran ok), "abandoned" or "".
func status(event map[string]any) string {
	if len(event) == 0 {
		return ""
	}
	decision := str(event["decision"])
	if decision == "abandoned" {
		return "abandoned"
	}
	ok, isBool := event["ok"].(bool)
	if decision == "rejected" || (isBool && !ok) {
		return "bad"
	}
	if isBool && ok {
		return "good"
	}
	return ""
}

// looksPython is _python: the code (IPython magics and shell lines blanked
// outside execute_python) must pass the checker.
func looksPython(code, tool string, checker CodeChecker) bool {
	if tool != "execute_python" {
		lines := pySplitLines(code)
		for i, line := range lines {
			t := strings.TrimLeftFunc(line, pyIsSpace)
			if strings.HasPrefix(t, "%") || strings.HasPrefix(t, "!") {
				lines[i] = "pass"
			}
		}
		code = strings.Join(lines, "\n")
	}
	return checker.Check(code) == nil
}

type curated struct {
	messages   []msg
	ratings    map[int]int
	preference []map[string]any
	kto        []map[string]any
}

type callInfo struct {
	i     int
	call  msg
	id    string
	tool  string
	event map[string]any
}

func isNumber(v any, n float64) bool {
	if x, ok := v.(json.Number); ok {
		f, err := x.Float64()
		return err == nil && f == n
	}
	return false
}

func msgList(items []msg) []any {
	out := make([]any, len(items))
	for i, m := range items {
		out[i] = m
	}
	return out
}

// curate turns one record into its curated messages and the pairs; panics with skip.
func curate(data map[string]any, recovery, includeReasoning bool, checker CodeChecker) curated {
	rawList, isList := data["messages"].([]any)
	if !isNumber(data["version"], RecordVersion) || !isList {
		panic(skip("unreadable"))
	}
	raw := make([]msg, len(rawList))
	for i, m := range rawList {
		mm, ok := m.(map[string]any)
		if !ok {
			panic(skip("unreadable"))
		}
		raw[i] = mm
	}
	events, _ := data["events"].(map[string]any)
	turns, _ := data["turns"].([]any)
	var users []int
	for i, m := range raw {
		if m["role"] == "user" {
			users = append(users, i)
		}
	}
	if len(users) == 0 {
		panic(skip("empty"))
	}
	outcome := func(k int) string {
		if k < len(turns) {
			if t, ok := turns[k].(map[string]any); ok {
				return str(t["outcome"])
			}
		}
		return ""
	}
	var done []int
	for k := range users {
		if outcome(k) == "done" {
			done = append(done, k)
		}
	}
	if len(done) == 0 {
		panic(skip("no_done_turn"))
	}

	base := make([]msg, len(raw))
	for i, m := range raw {
		base[i] = clean(m, includeReasoning)
	}
	bounds := append(append([]int{}, users...), len(raw))

	callsOf := func(k int) []callInfo {
		var found []callInfo
		for i := bounds[k]; i < bounds[k+1]; i++ {
			if base[i]["role"] != "assistant" {
				continue
			}
			list, _ := base[i]["tool_calls"].([]any)
			for _, c := range list {
				call := mustMap(c)
				id := str(call["id"])
				var event map[string]any
				if e, ok := events[id].(map[string]any); ok {
					event = e
				}
				found = append(found, callInfo{i: i, call: call, id: id, tool: toolName(call), event: event})
			}
		}
		return found
	}

	// Turns up to the last done one, cut earlier at a turn with an unresolved or abandoned call.
	limit := done[len(done)-1] + 1
	for k := 0; k < limit; k++ {
		calls := callsOf(k)
		statuses := make([]string, len(calls))
		problem := false
		for n, c := range calls {
			statuses[n] = status(c.event)
			problem = problem || statuses[n] == "abandoned"
		}
		if !recovery && !problem {
			for n, s := range statuses {
				if s != "bad" {
					continue
				}
				fixed := false
				for m := n + 1; m < len(calls); m++ {
					fixed = fixed || (statuses[m] == "good" && calls[m].tool == calls[n].tool)
				}
				if !fixed {
					problem = true
				}
			}
		}
		if problem {
			limit = k
			break
		}
	}
	var kept []int
	for _, k := range done {
		if k < limit {
			kept = append(kept, k)
		}
	}
	if len(kept) == 0 {
		if limit < done[len(done)-1]+1 {
			panic(skip("unresolved_failure"))
		}
		panic(skip("no_done_turn"))
	}
	last := kept[len(kept)-1]
	end := bounds[last+1]
	ratings := map[int]int{}
	if rm, ok := data["ratings"].(map[string]any); ok {
		for key, value := range rm {
			index, err := strconv.Atoi(pyStrip(key))
			if err != nil {
				continue
			}
			if n, ok := ratingOf(value); ok && index < end {
				ratings[index] = n
			}
		}
	}

	// Edited code as gold.
	cleaned := make([]msg, end)
	for i := 0; i < end; i++ {
		cleaned[i] = deepCopy(base[i]).(map[string]any)
	}
	for k := 0; k <= last; k++ {
		for _, c := range callsOf(k) {
			e := c.event
			code := str(e["executed_code"])
			ok, _ := e["ok"].(bool)
			if e == nil || e["decision"] != "edited" || !ok || code == "" {
				continue
			}
			if args, good := arguments(c.call); !good {
				continue
			} else if _, has := args["code"]; !has {
				continue
			}
			list, _ := cleaned[c.i]["tool_calls"].([]any)
			for n, item := range list {
				call := mustMap(item)
				if call["id"] == c.call["id"] {
					for key, val := range withCode(call, code) {
						call[key] = val
					}
					list[n] = call
				}
			}
			for i := c.i + 1; i < bounds[k+1]; i++ {
				m := cleaned[i]
				if m["role"] == "tool" && m["tool_call_id"] == c.call["id"] {
					if content, isStr := m["content"].(string); isStr {
						m["content"] = stripEditNote(content, code)
					}
				}
			}
		}
	}

	// Pairs, from the uncut messages of the kept turns.
	tools, _ := data["tools"].([]any)
	if tools == nil {
		tools = []any{}
	}
	result := curated{ratings: ratings}
	removed := map[string]bool{}
	cleanedCall := func(i int, id string, fallback msg) msg {
		list, _ := cleaned[i]["tool_calls"].([]any)
		for _, item := range list {
			if x := mustMap(item); x["id"] == id || (x["id"] == nil && id == "") {
				return x
			}
		}
		return fallback
	}
	for k := 0; k <= last; k++ {
		calls := callsOf(k)
		for n, c := range calls {
			s := status(c.event)
			src := base[c.i]
			mine := cleanedCall(c.i, c.id, c.call)
			if c.event != nil && c.event["decision"] == "edited" && s == "good" && str(c.event["executed_code"]) != "" {
				if args, ok := arguments(c.call); ok {
					if _, has := args["code"]; has {
						result.preference = append(result.preference, map[string]any{
							"source": "edited", "prompt": msgList(cleaned[:c.i]),
							"chosen": []any{only(cleaned[c.i], mine)}, "rejected": []any{only(src, c.call)}})
					}
				}
			}
			if s == "bad" {
				var later *callInfo
				for m := n + 1; m < len(calls); m++ {
					if status(calls[m].event) == "good" && calls[m].tool == c.tool {
						later = &calls[m]
						break
					}
				}
				if later != nil {
					good := cleanedCall(later.i, later.id, later.call)
					result.preference = append(result.preference, map[string]any{
						"source": "fixed", "prompt": msgList(cleaned[:c.i]),
						"chosen": []any{only(cleaned[later.i], good)}, "rejected": []any{only(cleaned[c.i], mine)}})
					removed[c.id] = true
				}
			}
			if s == "good" || s == "bad" {
				result.kto = append(result.kto, map[string]any{
					"source": "run", "prompt": msgList(cleaned[:c.i]),
					"completion": []any{only(cleaned[c.i], mine)}, "label": s == "good"})
			}
		}
	}
	indexes := make([]int, 0, len(ratings))
	for i := range ratings {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	for _, i := range indexes {
		if i < 0 || i >= len(cleaned) {
			continue
		}
		m := cleaned[i]
		if m["role"] == "assistant" && strings.TrimFunc(textOf(m["content"]), pyIsSpace) != "" {
			result.kto = append(result.kto, map[string]any{
				"source": "rating", "prompt": msgList(cleaned[:i]), "completion": []any{m}, "label": ratings[i] > 0})
		}
	}
	for _, item := range result.preference {
		item["tools"] = tools
	}
	for _, item := range result.kto {
		item["tools"] = tools
	}

	// Failed and rejected attempts that a later call fixed leave the conversation.
	if recovery {
		removed = map[string]bool{}
	}
	var final []msg
	for _, message := range cleaned {
		message = deepCopy(message).(map[string]any)
		if message["role"] == "tool" && removed[str(message["tool_call_id"])] {
			continue
		}
		if list, _ := message["tool_calls"].([]any); message["role"] == "assistant" && len(list) > 0 {
			var keep []any
			for _, c := range list {
				if !removed[str(mustMap(c)["id"])] {
					keep = append(keep, c)
				}
			}
			if len(keep) == 0 {
				delete(message, "tool_calls")
				if strings.TrimFunc(textOf(message["content"]), pyIsSpace) == "" {
					continue
				}
			} else {
				message["tool_calls"] = keep
			}
		}
		final = append(final, message)
	}

	// Format check.
	for _, message := range final {
		list, _ := message["tool_calls"].([]any)
		for _, c := range list {
			call := mustMap(c)
			args, ok := arguments(call)
			if !ok {
				panic(skip("format"))
			}
			name := toolName(call)
			for _, t := range CodeTools {
				if name == t {
					code, isStr := args["code"].(string)
					if !isStr || !looksPython(code, name, checker) {
						panic(skip("format"))
					}
				}
			}
		}
	}
	result.messages = final
	return result
}

func fingerprint(messages []msg) string {
	first := ""
	for _, m := range messages {
		if m["role"] == "user" {
			first = textOf(m["content"])
			break
		}
	}
	parts := []string{first}
	for _, m := range messages {
		list, _ := m["tool_calls"].([]any)
		for _, c := range list {
			call := mustMap(c)
			for _, t := range CodeTools {
				if toolName(call) == t {
					args, _ := arguments(call)
					code, has := args["code"]
					if !has {
						code = ""
					}
					s, isStr := code.(string)
					if !isStr {
						panic(bad{"code is not a string"})
					}
					parts = append(parts, s)
				}
			}
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// SplitOf is the split of a conversation, stable for its id.
func SplitOf(id string, split [3]float64) string {
	total := split[0] + split[1] + split[2]
	if total == 0 {
		total = 1.0
	}
	sum := sha256.Sum256([]byte(id))
	n := new(big.Int).SetBytes(sum[:])
	d := new(big.Int).Lsh(big.NewInt(1), 256)
	u, _ := new(big.Rat).SetFrac(n, d).Float64()
	if u < split[0]/total {
		return "train"
	}
	if u < (split[0]+split[1])/total {
		return "validation"
	}
	return "test"
}
