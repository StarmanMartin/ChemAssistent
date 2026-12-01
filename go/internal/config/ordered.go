package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Map is a JSON object that keeps its key order, like Python's dict: config.json
// keeps the order of its keys (and unknown keys) through a read-modify-write.
// Values are nil, bool, string, json.Number, *Map or []any (what ParseJSON
// returns); the setters also take int, float64, []string and the like (see
// Encode).
type Map struct {
	keys []string
	vals map[string]any
}

// NewMap is an empty Map.
func NewMap() *Map { return &Map{vals: map[string]any{}} }

// MapOf builds a Map from key, value, key, value, … (for tests and defaults).
func MapOf(kv ...any) *Map {
	m := NewMap()
	for i := 0; i+1 < len(kv); i += 2 {
		m.Set(kv[i].(string), kv[i+1])
	}
	return m
}

// Len is the number of keys.
func (m *Map) Len() int { return len(m.keys) }

// Keys is the keys in order (a copy).
func (m *Map) Keys() []string { return append([]string(nil), m.keys...) }

// Get returns the value and whether the key is there.
func (m *Map) Get(key string) (any, bool) { v, ok := m.vals[key]; return v, ok }

// Value is the value, nil when the key is not there (Python's data.get(key)).
func (m *Map) Value(key string) any { return m.vals[key] }

// Has reports whether the key is there.
func (m *Map) Has(key string) bool { _, ok := m.vals[key]; return ok }

// Set sets a key; a new key goes last, an existing one keeps its place.
func (m *Map) Set(key string, value any) {
	if _, ok := m.vals[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.vals[key] = value
}

// Delete removes a key.
func (m *Map) Delete(key string) {
	if _, ok := m.vals[key]; !ok {
		return
	}
	delete(m.vals, key)
	for i, k := range m.keys {
		if k == key {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			break
		}
	}
}

// Clone is a deep copy.
func (m *Map) Clone() *Map {
	out := NewMap()
	for _, k := range m.keys {
		out.Set(k, cloneValue(m.vals[k]))
	}
	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case *Map:
		return t.Clone()
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = cloneValue(e)
		}
		return out
	case []string:
		return append([]string(nil), t...)
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, e := range t {
			out[k] = e
		}
		return out
	}
	return v
}

// Str is Python's str(data.get(key) or ""): "" for a missing, null, false, 0,
// "" or empty value, else the value's text.
func (m *Map) Str(key string) string { return pyStrOr(m.vals[key]) }

// Truthy is Python's bool(data.get(key)).
func (m *Map) Truthy(key string) bool { return truthy(m.vals[key]) }

// BoolDefault is Python's bool(data.get(key, default)).
func (m *Map) BoolDefault(key string, def bool) bool {
	v, ok := m.vals[key]
	if !ok {
		return def
	}
	return truthy(v)
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		return err != nil || f != 0
	case int:
		return t != 0
	case int64:
		return t != 0
	case float64:
		return t != 0
	case *Map:
		return t.Len() > 0
	case []any:
		return len(t) > 0
	case []string:
		return len(t) > 0
	case map[string]string:
		return len(t) > 0
	}
	return true
}

// pyStr is Python's str(value) for the JSON scalars.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case string:
		return t
	case json.Number:
		return string(t)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return formatFloat(t)
	}
	b, _ := Encode(v, false)
	return string(b)
}

// pyStrOr is str(v or "").
func pyStrOr(v any) string {
	if !truthy(v) {
		return ""
	}
	return pyStr(v)
}

// isScalarNumberOrString is isinstance(v, (str, int, float)) (a bool is an int in Python).
func isScalarNumberOrString(v any) bool {
	switch v.(type) {
	case string, json.Number, bool, int, int64, float64:
		return true
	}
	return false
}

// --- decoding ---

// ParseJSON parses one JSON value; objects become *Map (key order kept), arrays
// []any, numbers json.Number (their text is kept).
func ParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("extra data after the JSON value")
	}
	return v, nil
}

// ParseMap parses a JSON object.
func ParseMap(data []byte) (*Map, error) {
	v, err := ParseJSON(data)
	if err != nil {
		return nil, err
	}
	m, ok := v.(*Map)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	return m, nil
}

const maxDepth = 200

func decodeValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("JSON nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil // string, json.Number, bool, nil
	}
	switch delim {
	case '{':
		m := NewMap()
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := kt.(string)
			if !ok {
				return nil, errors.New("bad object key")
			}
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			m.Set(key, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return m, nil
	case '[':
		list := []any{}
		for dec.More() {
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return list, nil
	}
	return nil, fmt.Errorf("unexpected %v", delim)
}

// --- encoding (Python's json.dumps(data, indent=2), ensure_ascii) ---

// Encode writes v like Python's json.dumps(v, indent=2) (indent false: compact
// with ", " and ": " separators). Every non-ASCII character is escaped as
// \uXXXX, as Python does by default, so both programs write the same bytes.
func Encode(v any, indent bool) ([]byte, error) {
	var buf bytes.Buffer
	e := encoder{buf: &buf, indent: indent}
	if err := e.value(v, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type encoder struct {
	buf    *bytes.Buffer
	indent bool
}

func (e *encoder) newline(level int) {
	if e.indent {
		e.buf.WriteByte('\n')
		e.buf.WriteString(strings.Repeat("  ", level))
	}
}

func (e *encoder) sep() {
	if e.indent {
		e.buf.WriteByte(',')
	} else {
		e.buf.WriteString(", ")
	}
}

func (e *encoder) value(v any, level int) error {
	switch t := v.(type) {
	case nil:
		e.buf.WriteString("null")
	case bool:
		if t {
			e.buf.WriteString("true")
		} else {
			e.buf.WriteString("false")
		}
	case string:
		writeString(e.buf, t)
	case json.Number:
		if t == "" {
			return errors.New("empty number")
		}
		e.buf.WriteString(string(t))
	case int:
		e.buf.WriteString(strconv.Itoa(t))
	case int64:
		e.buf.WriteString(strconv.FormatInt(t, 10))
	case float64:
		e.buf.WriteString(formatFloat(t))
	case *Map:
		return e.object(t.keys, func(k string) any { return t.vals[k] }, level)
	case map[string]string:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return e.object(keys, func(k string) any { return t[k] }, level)
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return e.object(keys, func(k string) any { return t[k] }, level)
	case []any:
		return e.array(len(t), func(i int) any { return t[i] }, level)
	case []string:
		return e.array(len(t), func(i int) any { return t[i] }, level)
	case []*Map:
		return e.array(len(t), func(i int) any { return t[i] }, level)
	default:
		return fmt.Errorf("cannot encode %T", v)
	}
	return nil
}

// Plain turns the *Map values of a parsed config (also nested ones) into
// map[string]any, for packages that take generic JSON values (docklayout).
func Plain(v any) any {
	switch t := v.(type) {
	case *Map:
		out := make(map[string]any, len(t.keys))
		for _, k := range t.keys {
			out[k] = Plain(t.vals[k])
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = Plain(item)
		}
		return out
	}
	return v
}

func (e *encoder) object(keys []string, get func(string) any, level int) error {
	if len(keys) == 0 {
		e.buf.WriteString("{}")
		return nil
	}
	e.buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			e.sep()
		}
		e.newline(level + 1)
		writeString(e.buf, k)
		e.buf.WriteString(": ")
		if err := e.value(get(k), level+1); err != nil {
			return err
		}
	}
	e.newline(level)
	e.buf.WriteByte('}')
	return nil
}

func (e *encoder) array(n int, get func(int) any, level int) error {
	if n == 0 {
		e.buf.WriteString("[]")
		return nil
	}
	e.buf.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			e.sep()
		}
		e.newline(level + 1)
		if err := e.value(get(i), level+1); err != nil {
			return err
		}
	}
	e.newline(level)
	e.buf.WriteByte(']')
	return nil
}

// formatFloat is Python's repr(float): the shortest digits, positional for
// exponents -4..15 (1234567.0, 1e+16, 1e-05), as json.dumps writes them.
func formatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64)
	exp, _ := strconv.Atoi(e[strings.IndexByte(e, 'e')+1:])
	if exp < -4 || exp >= 16 {
		return e
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// writeString is Python's encode_basestring_ascii.
func writeString(buf *bytes.Buffer, s string) {
	const hex = "0123456789abcdef"
	buf.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '"':
			buf.WriteString(`\"`)
		case r == '\\':
			buf.WriteString(`\\`)
		case r == '\n':
			buf.WriteString(`\n`)
		case r == '\r':
			buf.WriteString(`\r`)
		case r == '\t':
			buf.WriteString(`\t`)
		case r == '\b':
			buf.WriteString(`\b`)
		case r == '\f':
			buf.WriteString(`\f`)
		case r >= ' ' && r <= '~':
			buf.WriteByte(byte(r))
		case r >= 0x10000:
			r -= 0x10000
			hi, lo := 0xd800+(r>>10), 0xdc00+(r&0x3ff)
			for _, u := range []rune{hi, lo} {
				buf.WriteString(`\u`)
				buf.WriteByte(hex[u>>12&0xf])
				buf.WriteByte(hex[u>>8&0xf])
				buf.WriteByte(hex[u>>4&0xf])
				buf.WriteByte(hex[u&0xf])
			}
		default:
			buf.WriteString(`\u`)
			buf.WriteByte(hex[r>>12&0xf])
			buf.WriteByte(hex[r>>8&0xf])
			buf.WriteByte(hex[r>>4&0xf])
			buf.WriteByte(hex[r&0xf])
		}
	}
	buf.WriteByte('"')
}
