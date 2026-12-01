package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// pyDumps is Python's json.dumps(value, ensure_ascii=False, indent=1) for a JSON document: key order
// and number spelling are kept (the kernel wrote them with Python), strings are written unescaped
// (UTF-8), empty containers are "[]" and "{}".
func pyDumps(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out strings.Builder
	if err := dumpValue(dec, &out, 0); err != nil {
		return "", err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", fmt.Errorf("trailing data after the JSON value")
	}
	return out.String(), nil
}

func dumpString(out *strings.Builder, s string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	text := strings.TrimSuffix(buf.String(), "\n")
	// Python leaves U+2028/U+2029 as they are with ensure_ascii=False.
	text = strings.ReplaceAll(text, "\\u2028", "\u2028")
	text = strings.ReplaceAll(text, "\\u2029", "\u2029")
	out.WriteString(text)
}

func dumpValue(dec *json.Decoder, out *strings.Builder, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		closing := map[json.Delim]string{'[': "]", '{': "}"}[t]
		if !dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			out.WriteString(string(t) + closing)
			return nil
		}
		out.WriteString(string(t))
		for first := true; dec.More(); first = false {
			if !first {
				out.WriteString(",")
			}
			out.WriteString("\n" + strings.Repeat(" ", depth+1))
			if t == '{' {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				dumpString(out, key.(string))
				out.WriteString(": ")
			}
			if err := dumpValue(dec, out, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		out.WriteString("\n" + strings.Repeat(" ", depth) + closing)
	case string:
		dumpString(out, t)
	case json.Number:
		out.WriteString(t.String())
	case bool:
		if t {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case nil:
		out.WriteString("null")
	}
	return nil
}
