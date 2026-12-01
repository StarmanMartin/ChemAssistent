package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// orderedObject is a JSON object that keeps the order of its keys, like a
// Python dict: json.dumps(arguments, indent=2) of what the model sent must
// not reorder env or headers.
type orderedObject struct {
	keys   []string
	values map[string]any
}

func (o *orderedObject) set(key string, value any) {
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// parseOrdered decodes JSON keeping key order (a repeated key keeps its first
// position and its last value, as Python's dict does) and numbers as text.
func parseOrdered(raw string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	value, err := readOrdered(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("extra data after the JSON value")
	}
	return value, nil
}

func readOrdered(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &orderedObject{values: map[string]any{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyTok.(string)
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				obj.set(key, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		case '[':
			list := []any{}
			for dec.More() {
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
	default:
		return tok, nil
	}
	return nil, fmt.Errorf("unexpected JSON token")
}

// pyJSONString is json.dumps(s, ensure_ascii=False).
func pyJSONString(s string) string {
	var b bytes.Buffer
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
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// pyDump is json.dumps(v, indent=2, ensure_ascii=False). Plain maps are written
// with sorted keys (use orderedObject for dict order).
func pyDump(v any, level int) string {
	pad := strings.Repeat("  ", level+1)
	end := strings.Repeat("  ", level)
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return pyJSONString(x)
	case json.Number, float64, int, int64:
		return pyfmt.Str(x)
	case []string:
		list := make([]any, len(x))
		for i, item := range x {
			list[i] = item
		}
		return pyDump(list, level)
	case []any:
		if len(x) == 0 {
			return "[]"
		}
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pad + pyDump(item, level+1)
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + end + "]"
	case map[string]any:
		o := &orderedObject{values: map[string]any{}}
		for _, key := range sortedKeys(x) {
			o.set(key, x[key])
		}
		return pyDump(o, level)
	case *orderedObject:
		if len(x.keys) == 0 {
			return "{}"
		}
		parts := make([]string, len(x.keys))
		for i, key := range x.keys {
			parts[i] = pad + pyJSONString(key) + ": " + pyDump(x.values[key], level+1)
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + end + "}"
	}
	return pyJSONString(fmt.Sprint(v))
}

// IndentJSON is json.dumps(json.loads(raw), indent=2, ensure_ascii=False): the
// text the app shows on an MCP call's card (the model's arguments, key order
// kept). A text that is not JSON comes back as it is.
func IndentJSON(raw string) string {
	value, err := parseOrdered(raw)
	if err != nil {
		return raw
	}
	return pyDump(value, 0)
}

// MCPServerKeys are what add_mcp_server takes into the settings entry
// (config.normalize_mcp_server).
var MCPServerKeys = []string{"name", "command", "args", "env", "url", "headers"}

// MCPServerEntryJSON is mcp_server_entry for the arguments exactly as the model
// sent them (JSON text): nested objects (env, headers) keep their order.
func MCPServerEntryJSON(raw string) string {
	value, err := parseOrdered(raw)
	args, _ := value.(*orderedObject)
	if err != nil || args == nil {
		return "{}"
	}
	entry := &orderedObject{values: map[string]any{}}
	for _, key := range MCPServerKeys {
		if v, ok := args.values[key]; ok && truthy(v) {
			entry.set(key, v)
		}
	}
	return pyDump(entry, 0)
}

// MCPServerEntry is mcp_server_entry for decoded arguments: the settings entry
// the add_mcp_server card shows (JSON, editable). A decoded map has lost the
// order of nested objects; they are sorted by key. Prefer MCPServerEntryJSON
// when the raw arguments are at hand.
func MCPServerEntry(arguments map[string]any) string {
	entry := &orderedObject{values: map[string]any{}}
	for _, key := range MCPServerKeys {
		if v, ok := arguments[key]; ok && truthy(v) {
			entry.set(key, v)
		}
	}
	return pyDump(entry, 0)
}
