// Package resultview is the GTK-free part of the result pages under the cards (app.py's result_widget, cell_text,
// result_page, exchange_section, the tab and Links texts): which widget kind a result gets, the
// columns, the cell texts, the clipped texts. The widgets are built from these models in
// internal/ui (results*.go).
package resultview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Kind is the JSON type of a Value.
type Kind uint8

const (
	Null Kind = iota
	Bool
	Int
	Float
	String
	Array
	Object
)

// Value is a JSON value that keeps the key order of objects (a Python dict): result_widget builds
// its columns and sections in that order.
type Value struct {
	Kind  Kind
	Bool  bool
	Num   string // Int: the integer; Float: Python's repr of the float
	Str   string
	Items []Value  // Array items or Object values
	Keys  []string // Object keys (parallel to Items; a duplicate key keeps its first place, the last value)
}

// Parse reads one JSON document.
func Parse(raw []byte) (Value, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return Value{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return Value{}, fmt.Errorf("resultview: trailing data after the JSON value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return Value{}, err
	}
	switch t := tok.(type) {
	case nil:
		return Value{Kind: Null}, nil
	case bool:
		return Value{Kind: Bool, Bool: t}, nil
	case string:
		return Value{Kind: String, Str: t}, nil
	case json.Number:
		return number(string(t)), nil
	case json.Delim:
		if t == '[' {
			v := Value{Kind: Array}
			for dec.More() {
				item, err := parseValue(dec)
				if err != nil {
					return Value{}, err
				}
				v.Items = append(v.Items, item)
			}
			_, err := dec.Token()
			return v, err
		}
		v := Value{Kind: Object}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return Value{}, err
			}
			key, _ := keyTok.(string)
			item, err := parseValue(dec)
			if err != nil {
				return Value{}, err
			}
			v.set(key, item)
		}
		_, err := dec.Token()
		return v, err
	}
	return Value{}, fmt.Errorf("resultview: unexpected token %v", tok)
}

func (v *Value) set(key string, item Value) {
	for i, k := range v.Keys {
		if k == key {
			v.Items[i] = item
			return
		}
	}
	v.Keys = append(v.Keys, key)
	v.Items = append(v.Items, item)
}

// Get is the value of an object's key.
func (v Value) Get(key string) (Value, bool) {
	for i, k := range v.Keys {
		if k == key {
			return v.Items[i], true
		}
	}
	return Value{}, false
}

// Text is a string Value.
func Text(s string) Value { return Value{Kind: String, Str: s} }

// number is Python's int()/float() of a JSON number literal, kept as its json.dumps text.
func number(lit string) Value {
	if !strings.ContainsAny(lit, ".eE") {
		n, ok := new(big.Int).SetString(lit, 10)
		if ok {
			return Value{Kind: Int, Num: n.String()}
		}
		return Value{Kind: Int, Num: lit}
	}
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil && !math.IsInf(f, 0) {
		return Value{Kind: Float, Num: lit}
	}
	return Value{Kind: Float, Num: pyFloat(f)}
}

// pyFloat is float.__repr__ as json.dumps writes it.
func pyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	// shortest round-trip digits and the decimal exponent
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde+XX
	mant, expText, _ := strings.Cut(e, "e")
	exp, _ := strconv.Atoi(expText)
	digits := strings.Replace(mant, ".", "", 1)
	if exp < -4 || exp >= 16 {
		out := digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		s := "+"
		if exp < 0 {
			s, exp = "-", -exp
		}
		return sign + out + "e" + s + fmt.Sprintf("%02d", exp)
	}
	switch {
	case exp < 0:
		return sign + "0." + strings.Repeat("0", -exp-1) + digits
	case len(digits) <= exp+1:
		return sign + digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
	}
	return sign + digits[:exp+1] + "." + digits[exp+1:]
}

// Dumps is json.dumps(v, ensure_ascii=False) with indent (0: Python's default separators ", " and
// ": " on one line; n > 0: indent=n).
func Dumps(v Value, indent int) string {
	var b strings.Builder
	dump(&b, v, indent, 0)
	return b.String()
}

func dump(b *strings.Builder, v Value, indent, level int) {
	switch v.Kind {
	case Null:
		b.WriteString("null")
	case Bool:
		if v.Bool {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case Int, Float:
		b.WriteString(v.Num)
	case String:
		quote(b, v.Str)
	case Array, Object:
		open, closing := "[", "]"
		if v.Kind == Object {
			open, closing = "{", "}"
		}
		if len(v.Items) == 0 {
			b.WriteString(open + closing)
			return
		}
		b.WriteString(open)
		for i, item := range v.Items {
			if i > 0 {
				b.WriteString(",")
				if indent == 0 {
					b.WriteString(" ")
				}
			}
			if indent > 0 {
				b.WriteString("\n" + strings.Repeat(" ", indent*(level+1)))
			}
			if v.Kind == Object {
				quote(b, v.Keys[i])
				b.WriteString(": ")
			}
			dump(b, item, indent, level+1)
		}
		if indent > 0 {
			b.WriteString("\n" + strings.Repeat(" ", indent*level))
		}
		b.WriteString(closing)
	}
}

func quote(b *strings.Builder, s string) {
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
