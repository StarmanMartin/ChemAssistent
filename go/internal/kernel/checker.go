package kernel

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// Checker is a training.CodeChecker that asks the kernel (Python's ast.parse).
type Checker struct {
	Runtime *Runtime
	// Timeout per check (0 = one minute).
	Timeout time.Duration

	mu  sync.Mutex
	err error
}

var _ training.CodeChecker = (*Checker)(nil)

// Check implements training.CodeChecker.
func (c *Checker) Check(code string) error {
	limit := c.Timeout
	if limit <= 0 {
		limit = time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	err := c.Runtime.CheckCode(ctx, code)
	var syntax *SyntaxError
	if err != nil && !errors.As(err, &syntax) {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
	}
	return err
}

// Err is the first error that was no syntax error (the kernel was not
// reachable): the export is then not trustworthy, as every snippet failed the check.
func (c *Checker) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

var _ tools.ReadOnlyChecker = (*Runtime)(nil)
