package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// G19: compact answers for the chemotion_ tools (design §2.4).
const (
	compactMaxList   = 25
	compactMaxString = 2000
	compactMaxError  = 400
)

// HistoryTurnsToolMode is G19's agent.Options.HistoryTurns in tool mode (app and headless): tool results
// older than the last two user turns are shortened in requests; the stored messages stay complete.
const HistoryTurnsToolMode = 2

// isChemotionTool reports whether req is a call of one of chemotion_api's MCP tools.
func isChemotionTool(req Request) bool {
	return req.Target == TargetChemotion && strings.HasPrefix(req.Tool, tools.ChemotionPrefix)
}

// cnode is a decoded JSON value that keeps the key order of objects.
type cnode struct {
	kind   byte // 'o' object, 'a' array, 's' string, 'r' raw scalar
	keys   []string
	vals   []*cnode
	str    string
	raw    string
	nItems int // arrays: the original length
}

func parseNode(dec *json.Decoder) (*cnode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		n := &cnode{kind: 'a'}
		if t == '{' {
			n.kind = 'o'
		}
		for dec.More() {
			if t == '{' {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, k.(string))
			}
			v, err := parseNode(dec)
			if err != nil {
				return nil, err
			}
			n.vals = append(n.vals, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		n.nItems = len(n.vals)
		return n, nil
	case string:
		return &cnode{kind: 's', str: t}, nil
	case json.Number:
		return &cnode{kind: 'r', raw: t.String()}, nil
	case bool:
		if t {
			return &cnode{kind: 'r', raw: "true"}, nil
		}
		return &cnode{kind: 'r', raw: "false"}, nil
	}
	return &cnode{kind: 'r', raw: "null"}, nil
}

func (n *cnode) empty() bool {
	switch n.kind {
	case 'r':
		return n.raw == "null"
	case 's':
		return n.str == ""
	}
	return len(n.vals) == 0
}

// shrink applies the rules bottom-up and reports whether anything was clipped (cut list or string).
func (n *cnode) shrink() (clipped bool) {
	switch n.kind {
	case 's':
		if c := utf8.RuneCountInString(n.str); c > compactMaxString {
			n.str = string([]rune(n.str)[:compactMaxString]) + fmt.Sprintf("… (%d more characters)", c-compactMaxString)
			return true
		}
	case 'o':
		keys, vals := n.keys[:0:0], n.vals[:0:0]
		for i, v := range n.vals {
			if v.shrink() {
				clipped = true
			}
			if v.empty() {
				continue
			}
			keys = append(keys, n.keys[i])
			vals = append(vals, v)
		}
		n.keys, n.vals = keys, vals
	case 'a':
		if len(n.vals) > compactMaxList {
			more := len(n.vals) - compactMaxList
			n.vals = n.vals[:compactMaxList]
			defer func() { n.vals = append(n.vals, &cnode{kind: 's', str: fmt.Sprintf("… %d more", more)}) }()
			clipped = true
		}
		for _, v := range n.vals {
			if v.shrink() {
				clipped = true
			}
		}
	}
	return clipped
}

func (n *cnode) write(out *strings.Builder) {
	switch n.kind {
	case 's':
		dumpString(out, n.str)
	case 'r':
		out.WriteString(n.raw)
	case 'a':
		out.WriteByte('[')
		for i, v := range n.vals {
			if i > 0 {
				out.WriteByte(',')
			}
			v.write(out)
		}
		out.WriteByte(']')
	case 'o':
		out.WriteByte('{')
		for i, v := range n.vals {
			if i > 0 {
				out.WriteByte(',')
			}
			dumpString(out, n.keys[i])
			out.WriteByte(':')
			v.write(out)
		}
		out.WriteByte('}')
	}
}

// compactDumps is the compact form of a result: no indentation, entries of objects that are null, "",
// [] or {} dropped, lists cut to 25 items, strings to 2000 characters; key order and number spelling
// kept. clipped tells whether something was cut (the full result then stays the only copy in `exchange`).
func compactDumps(raw []byte) (text string, clipped bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	root, err := parseNode(dec)
	if err != nil {
		return "", false, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false, fmt.Errorf("trailing data after the JSON value")
	}
	clipped = root.shrink()
	var out strings.Builder
	root.write(&out)
	return out.String(), clipped, nil
}

// compactError is "Error: <last line>" plus the last "File ..." line of a traceback, if any.
func compactError(text string) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return "Error: the run failed."
	}
	clip := func(s string) string { return tools.ClipTo(s, compactMaxError) }
	last := lines[len(lines)-1]
	if len(lines) == 1 {
		return "Error: " + clip(last)
	}
	out := "Error: " + clip(last)
	for i := len(lines) - 2; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "File ") {
			return out + "\n" + clip(lines[i])
		}
	}
	return out
}

// chemotionAnswerText is AnswerText for a chemotion_ tool call.
func chemotionAnswerText(req Request, res Result) string {
	var parts []string
	if req.edited() {
		parts = append(parts, "The user edited the code before running it. This code ran:\n```python\n"+req.Code+"\n```")
	}
	if res.NewKernel {
		parts = append(parts, "The JupyterLab kernel is new (restarted): variables of earlier runs are gone.")
	}
	if !res.OK {
		parts = append(parts, compactError(res.Error))
	}
	if strings.TrimFunc(res.Stdout, pyIsSpace) != "" {
		parts = append(parts, "Printed output:\n"+res.Stdout)
	}
	if res.OK {
		if !hasResult(res.Result) {
			parts = append(parts, "`result` was not set.")
		} else if text, clipped, err := compactDumps(res.Result); err != nil {
			parts = append(parts, "result = "+string(res.Result))
		} else {
			parts = append(parts, "result = "+text)
			if clipped && len(res.Saved) > 0 {
				parts = append(parts, "full result in `exchange`: "+strings.Join(res.Saved, ", "))
			}
		}
	}
	parts = append(parts, res.Notes...)
	return tools.Clip(strings.Join(parts, "\n\n"))
}
