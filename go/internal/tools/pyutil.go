package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Python behaviours the answers depend on (str(), int(), splitlines(), strip(),
// the decoder with errors="replace", repr of floats). The model sees these
// texts, so they are reproduced rather than approximated.

// pyIsSpace is Python's str.isspace() for one rune (Go's unicode.IsSpace plus
// the separators U+001C..U+001F).
func pyIsSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

// pyStrip is str.strip().
func pyStrip(s string) string { return strings.TrimFunc(s, pyIsSpace) }

// runePrefix is s[:n] (n characters, like Python), not bytes.
func runePrefix(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// runeCount is len(s) of a Python str.
func runeCount(s string) int { return utf8.RuneCountInString(s) }

// pySplitlines is str.splitlines(): it splits at \n \r \r\n \v \f \x1c \x1d \x1e
// \x85 U+2028 U+2029 and, unlike split("\n"), gives no empty last element.
func pySplitlines(s string) []string {
	var lines []string
	start := 0
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			lines = append(lines, s[start:i])
			i += size
			start = i
		case '\r':
			lines = append(lines, s[start:i])
			i += size
			if i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
		default:
			i += size
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

// universalNewlines is what Python's text mode does: \r\n and \r become \n.
func universalNewlines(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// decodeReplace is bytes.decode("utf-8", errors="replace"): every maximal
// invalid subpart becomes one U+FFFD (Go's per-byte conversion would give
// several for a truncated sequence).
func decodeReplace(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r != utf8.RuneError || size > 1 {
			out.WriteString(string(data[i : i+size]))
			i += size
			continue
		}
		out.WriteRune(utf8.RuneError)
		i += maximalSubpart(data[i:])
	}
	return out.String()
}

// maximalSubpart is the length (>= 1) of the longest prefix of b that is the
// start of a valid UTF-8 sequence (what Python's decoder replaces by one U+FFFD).
func maximalSubpart(b []byte) int {
	lead := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		need = 1
	case lead == 0xE0:
		need, lo = 2, 0xA0
	case lead >= 0xE1 && lead <= 0xEC, lead == 0xEE, lead == 0xEF:
		need = 2
	case lead == 0xED:
		need, hi = 2, 0x9F
	case lead == 0xF0:
		need, lo = 3, 0x90
	case lead >= 0xF1 && lead <= 0xF3:
		need = 3
	case lead == 0xF4:
		need, hi = 3, 0x8F
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(b); k++ {
		c := b[n]
		if k == 0 {
			if c < lo || c > hi {
				break
			}
		} else if c < 0x80 || c > 0xBF {
			break
		}
		n++
	}
	return n
}

// truthy is Python's bool() of a JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	case *orderedObject:
		return len(x.keys) > 0
	}
	return true
}

// pyFloatRepr is repr(float): the shortest digits, fixed notation for
// exponents -4..15, else d.ddde+XX.
func pyFloatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // -d.ddde+XX
	sign := ""
	if e[0] == '-' {
		sign, e = "-", e[1:]
	}
	mant, expText, _ := strings.Cut(e, "e")
	exp, _ := strconv.Atoi(expText)
	digits := strings.Replace(mant, ".", "", 1)
	if exp >= -4 && exp < 16 {
		switch {
		case exp < 0:
			return sign + "0." + strings.Repeat("0", -exp-1) + digits
		case len(digits) <= exp+1:
			return sign + digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
		default:
			return sign + digits[:exp+1] + "." + digits[exp+1:]
		}
	}
	m := digits[:1]
	if len(digits) > 1 {
		m += "." + digits[1:]
	}
	expSign := "+"
	if exp < 0 {
		expSign, exp = "-", -exp
	}
	return fmt.Sprintf("%s%se%s%02d", sign, m, expSign, exp)
}

// pyStr is str(value) of a decoded JSON value, as an f-string shows it.
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return pyFloatRepr(x)
	case json.Number:
		return pyNumber(string(x))
	case []any, []string, map[string]any:
		return pyRepr(v)
	}
	return fmt.Sprint(v)
}

// pyNumber is how Python prints the number a JSON text decodes to.
func pyNumber(text string) string {
	if !strings.ContainsAny(text, ".eE") {
		return normInt(text)
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}
	return pyFloatRepr(f)
}

// normInt prints an integer text as Python does (no leading zeros, no "-0").
func normInt(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(strings.TrimPrefix(s, "-"), "0")
	switch {
	case s == "":
		return "0"
	case neg:
		return "-" + s
	}
	return s
}

// pyQuote is repr(str).
func pyQuote(s string) string {
	quote := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = `"`
	}
	var b strings.Builder
	b.WriteString(quote)
	for _, r := range s {
		switch {
		case string(r) == quote || r == '\\':
			b.WriteString(`\` + string(r))
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case !unicode.IsPrint(r) && r != ' ':
			if r < 0x100 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else if r < 0x10000 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(quote)
	return b.String()
}

// pyRepr is repr(value) of a decoded JSON value (lists and dicts too).
func pyRepr(v any) string {
	switch x := v.(type) {
	case string:
		return pyQuote(x)
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pyRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pyQuote(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := sortedKeys(x)
		parts := make([]string, len(keys))
		for i, key := range keys {
			parts[i] = pyQuote(key) + ": " + pyRepr(x[key])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return pyStr(v)
}

// pyTypeName is type(v).__name__ of a decoded JSON value.
func pyTypeName(v any) string {
	switch x := v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case string:
		return "str"
	case float64:
		return "float"
	case int, int64:
		return "int"
	case json.Number:
		if strings.ContainsAny(string(x), ".eE") {
			return "float"
		}
		return "int"
	case []any, []string:
		return "list"
	case map[string]any:
		return "dict"
	}
	return "object"
}

// pyInt is int(value): an integer, a float (truncated), a bool or a string of
// digits. The error texts are Python's (the model sees them as "Error: ...").
func pyInt(v any) (int, error) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case int:
		return x, nil
	case int64:
		return int(x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, fmt.Errorf("cannot convert float %s to integer", pyFloatRepr(x))
		}
		return clampInt(math.Trunc(x)), nil
	case json.Number:
		if n, err := strconv.ParseInt(string(x), 10, 64); err == nil {
			return int(n), nil
		}
		f, err := x.Float64()
		if err != nil {
			return 0, fmt.Errorf("invalid literal for int() with base 10: %s", pyQuote(string(x)))
		}
		return clampInt(math.Trunc(f)), nil
	case string:
		text := strings.ReplaceAll(pyStrip(x), "_", "")
		if n, err := strconv.ParseInt(text, 10, 64); err == nil && text != "" && !strings.HasPrefix(text, "+_") {
			return int(n), nil
		}
		return 0, fmt.Errorf("invalid literal for int() with base 10: %s", pyQuote(x))
	}
	return 0, fmt.Errorf("int() argument must be a string, a bytes-like object or a real number, not '%s'", pyTypeName(v))
}

func clampInt(f float64) int {
	switch {
	case f > math.MaxInt32*1e6:
		return math.MaxInt32 * 1000000
	case f < -math.MaxInt32*1e6:
		return -math.MaxInt32 * 1000000
	}
	return int(f)
}

// pathName is PurePath(s).name: the last component, "" for "/" or ".".
func pathName(s string) string {
	if runtime.GOOS == "windows" {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	name := ""
	for _, part := range strings.Split(s, "/") {
		if part != "" && part != "." {
			name = part
		}
	}
	return name
}

// ReadText is Path.read_text(encoding="utf-8", errors="replace"): invalid bytes
// become U+FFFD and \r\n, \r become \n.
func ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return universalNewlines(decodeReplace(data)), nil
}

// PySplitlines is Python's str.splitlines().
func PySplitlines(s string) []string { return pySplitlines(s) }

// PyStrip is Python's str.strip().
func PyStrip(s string) string { return pyStrip(s) }
