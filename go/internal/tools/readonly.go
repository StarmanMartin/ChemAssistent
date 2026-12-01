package tools

import (
	"context"
	"errors"
)

// ReadOnlyChecker decides whether a Chemotion snippet only reads (Python's
// agent.looks_read_only), for the auto-run mode "readonly". Go never starts
// Python, so the real one runs in the Jupyter kernel (kernel.Runtime).
//
// ok is true for a read-only snippet; otherwise reason says why not (the
// card's status line shows it). An error (kernel unreachable, ...) means "not
// read-only": the user decides; use ReadOnlyReason for the card's text.
type ReadOnlyChecker interface {
	ReadOnly(ctx context.Context, code string) (ok bool, reason string, err error)
}

// ReadOnlyFunc adapts a function.
type ReadOnlyFunc func(ctx context.Context, code string) (bool, string, error)

// ReadOnly implements ReadOnlyChecker.
func (f ReadOnlyFunc) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	return f(ctx, code)
}

// NeverReadOnly is the checker without a kernel: nothing is auto-run.
type NeverReadOnly struct{}

// ReadOnly implements ReadOnlyChecker.
func (NeverReadOnly) ReadOnly(context.Context, string) (bool, string, error) {
	return false, "the read-only check needs JupyterLab", nil
}

// ReadOnlyReason runs c and folds an error into the answer: (false, text).
// The text of an error is for the card's status line.
func ReadOnlyReason(ctx context.Context, c ReadOnlyChecker, code string) (bool, string) {
	if c == nil {
		ok, why, _ := NeverReadOnly{}.ReadOnly(ctx, code)
		return ok, why
	}
	ok, why, err := c.ReadOnly(ctx, code)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return false, "the read-only check was cancelled"
		}
		return false, "the read-only check in JupyterLab failed: " + err.Error()
	}
	if !ok && why == "" {
		why = "the code was not recognised as read-only"
	}
	return ok, why
}
