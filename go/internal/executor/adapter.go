package executor

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

// unwindGrace is how long an Execute whose context was cancelled (the Runtime does that only just
// before it restarts the kernel) waits for the interrupt it triggers: short, the restart follows.
const unwindGrace = time.Second

// client is the part of *jupyter.Client the adapter needs (a fake in tests).
type client interface {
	Execute(ctx context.Context, kernelID, code string, opt jupyter.ExecuteOptions) (*jupyter.Outcome, error)
	Interrupt(ctx context.Context, kernelID string) error
	Restart(ctx context.Context, kernelID string) error
	Shutdown(ctx context.Context, kernelID string) error
	CloseSession(ctx context.Context, path string) error
}

// kernelAdapter is jupyter.Client + a kernel id as a kernel.Kernel. The Runtime owns timeout,
// interrupt and restart: Execute passes no timeout, only ctx.
type kernelAdapter struct {
	client   client
	id       string
	notebook string // the session's notebook; closing it ends the kernel too
}

var _ kernel.Kernel = (*kernelAdapter)(nil)

// NewKernel is the Jupyter kernel with the given id as a kernel.Kernel. notebook is the session's
// notebook (Shutdown closes that session too; "" = only the kernel).
func NewKernel(c *jupyter.Client, kernelID, notebook string) kernel.Kernel {
	return &kernelAdapter{client: c, id: kernelID, notebook: notebook}
}

// Execute runs code and maps the outcome to a kernel.Reply.
func (a *kernelAdapter) Execute(ctx context.Context, code string, opts kernel.ExecOptions) (kernel.Reply, error) {
	out, err := a.client.Execute(ctx, a.id, code, jupyter.ExecuteOptions{
		Grace: unwindGrace, Silent: opts.Silent, NoHistory: !opts.StoreHistory, UserExpressions: opts.UserExpressions})
	if err != nil {
		return kernel.Reply{}, err
	}
	return replyOf(out), nil
}

func replyOf(out *jupyter.Outcome) kernel.Reply {
	reply := kernel.Reply{Status: "ok", Text: out.Stdout, Outputs: out.Outputs, ExecutionCount: out.ExecutionCount}
	if !out.OK {
		reply.Status = "error"
		name, value := out.ErrName, out.ErrValue
		if name == "" && value == "" {
			value = out.Error
		}
		reply.Error = &kernel.ExecError{Name: name, Value: value, Traceback: out.Error}
	}
	if len(out.UserExpressions) > 0 {
		reply.UserExpressions = map[string]kernel.Expression{}
		for name, e := range out.UserExpressions {
			reply.UserExpressions[name] = kernel.Expression{Status: e.Status, Data: e.Data, ErrName: e.EName, ErrValue: e.EValue}
		}
	}
	return reply
}

// Interrupt interrupts the kernel.
func (a *kernelAdapter) Interrupt(ctx context.Context) error { return a.client.Interrupt(ctx, a.id) }

// Restart restarts the kernel and returns when it answers.
func (a *kernelAdapter) Restart(ctx context.Context) error { return a.client.Restart(ctx, a.id) }

// Shutdown ends the session and the kernel.
func (a *kernelAdapter) Shutdown(ctx context.Context) error {
	var first error
	if a.notebook != "" {
		first = a.client.CloseSession(ctx, a.notebook)
	}
	if err := a.client.Shutdown(ctx, a.id); err != nil && first == nil {
		first = err
	}
	return first
}

// startDirectory asks the kernel for the parent of its working directory (a silent request, no
// history): the Chemotion kernel's notebook lives in <conversation folder>/jobs, so that parent is
// the conversation's folder on the server, which the snippets get as `exchange`.
func (a *kernelAdapter) startDirectory(ctx context.Context) (string, error) {
	const expr = "(lambda os: os.path.dirname(os.getcwd()).encode('utf-8').hex())(__import__('os'))"
	rep, err := a.Execute(ctx, "", kernel.ExecOptions{Silent: true, UserExpressions: map[string]string{"d": expr}})
	if err != nil {
		return "", err
	}
	e, ok := rep.UserExpressions["d"]
	if !ok || e.Status != "ok" {
		return "", errNoDirectory
	}
	var text string
	if raw, ok := e.Data["text/plain"]; ok {
		text = strings.Trim(strings.TrimSpace(unquoteJSON(raw)), `'"`)
	}
	data, err := hex.DecodeString(text)
	if err != nil || len(data) == 0 {
		return "", errNoDirectory
	}
	return string(data), nil
}
