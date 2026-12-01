package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Message is one OpenAI chat message as the Python agent keeps it: a JSON
// object. Parts of a list content are Messages too.
type Message = map[string]any

// truthy is Python's truth value of a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case []any:
		return len(x) > 0
	case []Message:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// pyStr is Python's str() of a decoded JSON value (None for nil).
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
	case float64:
		if x == float64(int64(x)) && x < 1e16 && x > -1e16 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

// toInt reads an integer-valued JSON number.
func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), x == float64(int(x))
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	}
	return 0, false
}

// number normalizes a JSON number like Python's json would have decoded it:
// an integer stays an integer (int64), anything else is a float64.
func number(v any) (any, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		return x, true
	case json.Number:
		if !strings.ContainsAny(string(x), ".eE") {
			if n, err := x.Int64(); err == nil {
				return n, true
			}
		}
		f, err := x.Float64()
		return f, err == nil
	}
	return nil, false
}

func asMap(v any) Message {
	m, _ := v.(map[string]any)
	return m
}

// partList lists a content that is a list (either []any or []Message).
func partList(content any) ([]any, bool) {
	switch x := content.(type) {
	case []any:
		return x, true
	case []Message:
		out := make([]any, len(x))
		for i, p := range x {
			out[i] = p
		}
		return out, true
	}
	return nil, false
}
