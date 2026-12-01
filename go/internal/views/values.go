package views

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// OrderKey is the reserved key under which ParseJSON records the key order of
// every object it decodes (a []string). Python's dicts keep their insertion
// order and a few views depend on it (elemental composition, custom fields,
// layers with equal positions); a Go map does not. Data that did not come from
// ParseJSON has no such key: the keys are then sorted.
const OrderKey = "\x00keys"

// ParseJSON decodes a JSON object like json.Unmarshal into map[string]any,
// but numbers stay json.Number (an int stays distinguishable from a float)
// and every object remembers its key order (OrderKey). The raw JSON of the
// server should be decoded with it for exact views.
func ParseJSON(raw []byte) (map[string]any, error) {
	value, err := ParseJSONValue(raw)
	if err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("views: JSON object expected")
	}
	return object, nil
}

// ParseJSONValue is ParseJSON for any JSON value.
func ParseJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("views: extra data after the JSON value")
	}
	return value, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	if delim == '[' {
		list := []any{}
		for dec.More() {
			item, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return list, nil
	}
	object := map[string]any{}
	keys := []string{}
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyToken.(string)
		item, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		if _, dup := object[key]; !dup {
			keys = append(keys, key)
		}
		object[key] = item
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	object[OrderKey] = keys
	return object, nil
}

// keysOf is the keys of a decoded object in Python's iteration order.
func keysOf(m map[string]any) []string {
	var keys []string
	seen := map[string]bool{}
	if order, ok := m[OrderKey].([]string); ok {
		for _, key := range order {
			if _, present := m[key]; present && !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}
	}
	var rest []string
	for key := range m {
		if key != OrderKey && !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// -- Python semantics ----------------------------------------------------------

// pyStrip is str.strip(): Unicode white space plus the separators \x1c-\x1f.
func pyStrip(text string) string {
	return strings.TrimFunc(text, pySpace)
}

func pySpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

func pyLstrip(text string) string { return strings.TrimLeftFunc(text, pySpace) }

// truthy is Python's bool(value) of a decoded JSON value.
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
		f, err := strconv.ParseFloat(string(x), 64)
		return err != nil || f != 0
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	case map[string]any:
		return len(keysOf(x)) > 0
	}
	return true
}

// numberKind says whether v is a JSON number: isNum, and whether Python would
// hold it as an int (bool does not count here). A float64 that is whole counts
// as an int: it cannot be told from one (ParseJSON keeps the difference).
func numberKind(v any) (f float64, isNum, isInt bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true, true
	case int64:
		return float64(x), true, true
	case float64:
		return x, true, x == math.Trunc(x) && !math.IsInf(x, 0) && math.Abs(x) < 1e18
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, false, false
		}
		return f, true, !strings.ContainsAny(string(x), ".eE")
	}
	return 0, false, false
}

// isPyInt is isinstance(v, int) without bool.
func isPyInt(v any) bool {
	_, _, isInt := numberKind(v)
	return isInt
}

// intValue is the int of a JSON integer (and of a bool, as Python's isinstance(v, int) has it).
func intValue(v any) (int64, bool) {
	if b, ok := v.(bool); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	if f, isNum, isInt := numberKind(v); isNum && isInt {
		return int64(f), true
	}
	return 0, false
}

// pyFloat is float(text) for a string (None where Python raises).
func pyFloat(text string) (float64, bool) {
	text = pyStrip(text)
	if text == "" || strings.ContainsAny(text, "xXpP") {
		return 0, false
	}
	if strings.Contains(text, "_") {
		for i := 0; i < len(text); i++ {
			if text[i] == '_' && (i == 0 || i == len(text)-1 || !isDigit(text[i-1]) || !isDigit(text[i+1])) {
				return 0, false
			}
		}
		text = strings.ReplaceAll(text, "_", "")
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// number is element_views._number: float(value) unless None/bool/not a number/nan/inf.
func number(v any) (float64, bool) {
	var f float64
	switch x := v.(type) {
	case string:
		parsed, ok := pyFloat(x)
		if !ok {
			return 0, false
		}
		f = parsed
	default:
		parsed, isNum, _ := numberKind(v)
		if !isNum {
			return 0, false
		}
		f = parsed
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// nonZero is `_number(v) or None`: the number unless it is missing or 0.
func nonZero(v any) (float64, bool) {
	f, ok := number(v)
	return f, ok && f != 0
}

// str is Python's str(value) of a decoded JSON value (a list or dict gives its repr).
func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any, map[string]any:
		return pyRepr(v)
	case float64:
		return floatText(x)
	}
	return pyfmt.Str(v)
}

// floatText is str() of a float64 that may stand for an int (see numberKind).
func floatText(f float64) string {
	if _, _, isInt := numberKind(f); isInt {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return pyfmt.FloatRepr(f)
}

func pyRepr(v any) string {
	switch x := v.(type) {
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pyRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := keysOf(x)
		parts := make([]string, len(keys))
		for i, key := range keys {
			parts[i] = pyfmt.Quote(key) + ": " + pyRepr(x[key])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case string:
		return pyfmt.Quote(x)
	case float64:
		return floatText(x)
	}
	return pyfmt.Str(v)
}

// strOr is str(a or b or ... or ""): the first truthy value as text.
func strOr(values ...any) string {
	for _, v := range values {
		if truthy(v) {
			return str(v)
		}
	}
	return ""
}

// plain is a decoded value without the key-order bookkeeping, for values passed through to a model (an id).
func plain(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, item := range x {
			if key != OrderKey {
				out[key] = plain(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = plain(item)
		}
		return out
	}
	return v
}

func dict(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func list(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func isDict(v any) bool { _, ok := v.(map[string]any); return ok }

func get(m map[string]any, key string) any {
	if m == nil {
		return nil
	}
	return m[key]
}

func gets(m map[string]any, key string) string { return strOr(get(m, key)) }

// eqStr is `v == "x"` for a decoded JSON value.
func eqStr(v any, s string) bool {
	text, ok := v.(string)
	return ok && text == s
}

// -- json.dumps(value, ensure_ascii=False) ------------------------------------------

func pyJSONDump(v any) string {
	var b strings.Builder
	dumpValue(&b, v)
	return b.String()
}

func dumpValue(b *strings.Builder, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		dumpString(b, x)
	case []any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			dumpValue(b, item)
		}
		b.WriteByte(']')
	case map[string]any:
		b.WriteByte('{')
		for i, key := range keysOf(x) {
			if i > 0 {
				b.WriteString(", ")
			}
			dumpString(b, key)
			b.WriteString(": ")
			dumpValue(b, x[key])
		}
		b.WriteByte('}')
	case float64:
		b.WriteString(floatText(x))
	default:
		b.WriteString(pyfmt.Str(v))
	}
}

func dumpString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
