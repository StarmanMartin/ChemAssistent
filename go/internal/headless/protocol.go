// Package headless is the program behind the Python package `chemassistent`: the assistant without a
// window, driven over JSON lines on stdin/stdout (design dev/g8/design.md, section 1). The Python
// wrapper starts `chem-assistent-headless`, sends requests and answers the approval of code.
//
// The package is GTK-free and cgo-free. It builds on agent (headless prompts and tools), executor
// (every snippet runs in a JupyterLab kernel; without JupyterLab there is no headless assistant),
// config, apiversions and kernel (the release chosen from the server's ELN version, T22).
package headless

import (
	"bytes"
	"encoding/json"
	"io"
	"sync"
)

// Error kinds of an error response.
const (
	KindConfig   = "config"
	KindAgent    = "agent"
	KindStopped  = "stopped"
	KindJupyter  = "jupyter"
	KindProtocol = "protocol"
	KindInternal = "internal"
)

// request is one line from the wrapper: a request (ID set), or an approval answer / cancel without
// an answer line (Method "approve" has no ID).
type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// hasID says whether the request wants a response.
func (r request) hasID() bool { return len(r.ID) > 0 && string(r.ID) != "null" }

// failure is an error response's body.
type failure struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func (f *failure) Error() string { return f.Kind + ": " + f.Message }

func fail(kind, message string) *failure { return &failure{Kind: kind, Message: message} }

// writer writes protocol lines; one at a time, whole lines.
type writer struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *writer) line(v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil { // cannot happen for our values; keep the line protocol alive
		buf.Reset()
		_ = json.NewEncoder(&buf).Encode(map[string]any{"error": map[string]any{"kind": KindInternal, "message": err.Error()}})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = w.out.Write(buf.Bytes())
}

func (w *writer) respond(id json.RawMessage, result any) {
	if result == nil {
		result = map[string]any{}
	}
	w.line(map[string]any{"id": id, "result": result})
}

func (w *writer) respondError(id json.RawMessage, f *failure) {
	w.line(map[string]any{"id": id, "error": f})
}

func (w *writer) event(name string, fields map[string]any) {
	m := map[string]any{"event": name}
	for k, v := range fields {
		m[k] = v
	}
	w.line(m)
}
