// Package kernel runs the app's Python in a Jupyter kernel (G3: JupyterLab is
// the only runtime; Go never starts Python itself).
//
// The Python that runs there lives in py/*.py (embedded, sent to the kernel as
// code): preamble.py is chemotion_runner.py for a kernel (login, one fresh
// namespace per snippet, to_jsonable), provision.py installs a chemotion_api
// release with the kernel's pip, readonly.py is agent.looks_read_only,
// codecheck.py is training's ast.parse check and apiref.py is
// gen_api_reference.py. Runtime drives them through the Kernel interface,
// which the Jupyter client (internal/jupyter) satisfies.
package kernel

import (
	"context"
	"encoding/json"
)

// ExecOptions are the knobs of one execute_request.
type ExecOptions struct {
	// Silent: no outputs on iopub, no execute_input broadcast, no history.
	Silent bool
	// StoreHistory records the cell in the kernel's history (ignored when Silent).
	StoreHistory bool
	// UserExpressions are evaluated after the code, name -> expression.
	UserExpressions map[string]string
}

// Expression is the answer to one user expression.
type Expression struct {
	Status string // "ok" or "error"
	// Data is the mime bundle of an ok one ("application/json", "text/plain").
	Data map[string]json.RawMessage
	// ErrName and ErrValue describe an "error" one.
	ErrName, ErrValue string
}

// ExecError is the error of a cell that raised.
type ExecError struct {
	Name, Value string
	// Traceback is the traceback text (ANSI codes stripped).
	Traceback string
}

// Reply is what one execution produced.
type Reply struct {
	// Status is the execute_reply's status: "ok", "error" or "aborted".
	Status string
	// Text is the stream output (stdout and stderr) in order.
	Text string
	// Outputs are the nbformat outputs (execute_result, display_data, ...).
	Outputs []map[string]any
	// Error is set when the cell raised.
	Error *ExecError
	// UserExpressions by name.
	UserExpressions map[string]Expression
	// ExecutionCount of the cell (nil for silent ones).
	ExecutionCount *int
}

// OK is a finished cell that did not raise.
func (r Reply) OK() bool { return r.Status == "ok" && r.Error == nil }

// Kernel is one running kernel. Execute blocks until the kernel is idle again
// and has replied, or until ctx is done (then it returns ctx's error; the
// caller interrupts). Restart returns when the new kernel answers. The Jupyter
// client of internal/jupyter satisfies it (round 2).
type Kernel interface {
	Execute(ctx context.Context, code string, opts ExecOptions) (Reply, error)
	Interrupt(ctx context.Context) error
	Restart(ctx context.Context) error
	Shutdown(ctx context.Context) error
}
