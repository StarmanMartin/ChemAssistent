package kernel

import (
	"embed"
	"encoding/base64"
	"strconv"
	"strings"
)

//go:embed py/*.py
var pyFiles embed.FS

// PySource is the text of an embedded py/ file.
func PySource(name string) string {
	b, err := pyFiles.ReadFile("py/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// pyStr is a Python string literal (Go's \x, \u and \U escapes of
// strconv.QuoteToASCII are valid Python ones).
func pyStr(s string) string { return strconv.QuoteToASCII(s) }

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// callCell is the cell that calls function(args...) in the kernel. The answer
// is kept as JSON in _ca_reply_obj, which the request's user expression
// returns as application/json. No exception leaves the cell: a traceback
// would show the cell's source line, which may hold a credential.
func callCell(function string, args ...any) string {
	lits := make([]string, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case int:
			lits[i] = strconv.Itoa(v)
		default:
			lits[i] = pyStr(v.(string))
		}
	}
	return "try:\n    _ca_last = " + function + "(" + strings.Join(lits, ", ") + ")\n" +
		"except BaseException as _ca_e:\n" +
		"    _ca_last = {'ok': False, 'ename': type(_ca_e).__name__, 'error': 'call failed: ' + type(_ca_e).__name__}\n" +
		"try:\n    from IPython.display import JSON as _CaJSON\n    import json as _ca_j\n" +
		"    _ca_reply_obj = _CaJSON(_ca_j.loads(_ca_j.dumps(_ca_last, default=str)))\n" +
		"except BaseException:\n    _ca_reply_obj = None\n"
}

// replyExpressions asks for the answer of callCell.
var replyExpressions = map[string]string{"r": "_ca_reply_obj"}
