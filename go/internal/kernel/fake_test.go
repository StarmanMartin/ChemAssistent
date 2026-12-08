package kernel

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// call is one request the fake kernel saw.
type call struct {
	Code string
	Opts ExecOptions
}

// fakeKernel is a scripted Kernel: handler answers one Execute. Without a
// handler every cell answers ok with an empty JSON object.
type fakeKernel struct {
	mu         sync.Mutex
	calls      []call
	interrupts int
	restarts   int
	shutdowns  int
	handler    func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error)
	// onInterrupt is called by Interrupt (e.g. to release a blocked Execute).
	onInterrupt func(f *fakeKernel)
	restartErr  error
}

func (f *fakeKernel) Execute(ctx context.Context, code string, opts ExecOptions) (Reply, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{code, opts})
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return jsonReply(map[string]any{"ok": true}), nil
	}
	return h(f, code, opts, ctx)
}

func (f *fakeKernel) Interrupt(ctx context.Context) error {
	f.mu.Lock()
	f.interrupts++
	fn := f.onInterrupt
	f.mu.Unlock()
	if fn != nil {
		fn(f)
	}
	return nil
}

func (f *fakeKernel) Restart(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarts++
	return f.restartErr
}

func (f *fakeKernel) Shutdown(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shutdowns++
	return nil
}

func (f *fakeKernel) snapshot() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

// jsonReply is a finished cell whose user expression "r" holds v as application/json.
func jsonReply(v any) Reply {
	raw, _ := json.Marshal(v)
	return Reply{Status: "ok", UserExpressions: map[string]Expression{
		"r": {Status: "ok", Data: map[string]json.RawMessage{"application/json": raw}},
	}}
}

// fn is which kernel function a call cell invokes ("_ca_run", "_ca_login", ...), or
// "define:<file>" for a py/ file's source, or "".
func fn(code string) string {
	for _, name := range []string{"_ca_provision", "_ca_setup", "_ca_login", "_ca_run", "_ca_readonly",
		"_ca_codecheck", "_ca_apiref", "_ca_mcp_tools", "_ca_mcp_render"} {
		if strings.Contains(code, "_ca_last = "+name+"(") {
			return name
		}
	}
	for _, file := range []string{"preamble.py", "provision.py", "readonly.py", "codecheck.py", "apiref.py", "mcpcatalog.py"} {
		if code == PySource(file) {
			return "define:" + file
		}
	}
	return ""
}

// names lists fn() of every call.
func names(f *fakeKernel) []string {
	var out []string
	for _, c := range f.snapshot() {
		out = append(out, fn(c.Code))
	}
	return out
}

// goodKernel answers like a healthy kernel for the standard sequence; run is the answer of _ca_run.
func goodKernel(run func(code string) map[string]any) *fakeKernel {
	return &fakeKernel{handler: func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		switch fn(code) {
		case "_ca_provision":
			return jsonReply(map[string]any{"ok": true, "cached": true, "target": "/home/x/t", "python": "3.14.0", "seconds": 0.1}), nil
		case "_ca_setup":
			return jsonReply(map[string]any{"ok": true, "python": "3.14.0", "dist_version": "402.0.1", "libmagic": true}), nil
		case "_ca_login":
			return jsonReply(map[string]any{"ok": true}), nil
		case "_ca_run":
			if run != nil {
				return jsonReply(run(code)), nil
			}
			return jsonReply(map[string]any{"ok": true, "stdout": "", "result": nil, "error": ""}), nil
		case "_ca_readonly":
			return jsonReply(map[string]any{"ok": true, "reason": ""}), nil
		case "":
			return Reply{Status: "ok"}, nil
		}
		return Reply{Status: "ok"}, nil
	}}
}

func eventually(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return cond()
}
