package executor

import (
	"context"
	"sync"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// CheckerNotebook is the checker kernel's notebook, below the user's JupyterLab folder.
const CheckerNotebook = "readonly-check.ipynb"

// Checker runs the "readonly" auto-run check (agent.looks_read_only) in a kernel of its own that
// never runs a snippet (owner decision T14). In the Chemotion kernel a snippet could reset the
// check's lists in __main__ and make every later snippet "read-only"; the Python app ran the check
// in its own process, out of the snippets' reach. The app makes one Checker for all conversations
// and passes it as Options.Checker.
type Checker struct {
	client *jupyter.Client
	path   string // the notebook whose kernel runs the check

	mu sync.Mutex
	rt *kernel.Runtime
}

var _ tools.ReadOnlyChecker = (*Checker)(nil)

// NewChecker makes a Checker on folder/CheckerNotebook of client's server (folder: the user's
// JupyterLab folder, config's jupyter_folder). The kernel starts with the first check.
func NewChecker(client *jupyter.Client, folder string) *Checker {
	path := CheckerNotebook
	if folder != "" {
		path = folder + "/" + CheckerNotebook
	}
	return &Checker{client: client, path: path}
}

// ReadOnly is agent.looks_read_only(code) in the checker kernel; an error means "do not auto-run".
func (c *Checker) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	rt, err := c.runtime(ctx)
	if err != nil {
		return false, "", err
	}
	ok, reason, err := rt.ReadOnly(ctx, code)
	if err != nil { // a culled or crashed kernel: start a new one with the next check
		c.mu.Lock()
		if c.rt == rt {
			c.rt = nil
			_ = rt.Close(context.WithoutCancel(ctx))
		}
		c.mu.Unlock()
	}
	return ok, reason, err
}

func (c *Checker) runtime(ctx context.Context) (*kernel.Runtime, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rt != nil {
		return c.rt, nil
	}
	if err := ensureNotebook(ctx, c.client, c.path, "# ChemAssistent's read-only check\n\n"+
		"This kernel only checks whether the assistant's code just reads (the \"readonly\" auto-run "+
		"mode). It never runs that code. It is not meant to be edited."); err != nil {
		return nil, err
	}
	id, err := c.client.Session(ctx, c.path)
	if err != nil {
		return nil, err
	}
	// No release, no login: the check only needs readonly.py.
	c.rt = kernel.New(&kernelAdapter{client: c.client, id: id, notebook: c.path}, kernel.Options{})
	return c.rt, nil
}

// Close shuts the checker kernel down (the app's end).
func (c *Checker) Close(ctx context.Context) error {
	c.mu.Lock()
	rt := c.rt
	c.rt = nil
	c.mu.Unlock()
	if rt == nil {
		return nil
	}
	return rt.Close(ctx)
}

// ensureNotebook writes an empty notebook with one markdown cell when path does not exist yet.
func ensureNotebook(ctx context.Context, client *jupyter.Client, path, intro string) error {
	m, err := client.Get(ctx, path, false, "")
	if err != nil || m != nil {
		return err
	}
	return client.WriteNotebook(ctx, path, map[string]any{
		"cells": []map[string]any{{"cell_type": "markdown", "metadata": map[string]any{}, "source": intro}},
		"metadata": map[string]any{
			"kernelspec":    map[string]any{"name": jupyter.KernelName, "display_name": "Python 3", "language": "python"},
			"language_info": map[string]any{"name": "python"}},
		"nbformat": 4, "nbformat_minor": 5})
}
