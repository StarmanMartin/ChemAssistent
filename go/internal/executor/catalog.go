package executor

import (
	"context"
	"errors"
	pathpkg "path"
	"sync"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

// CatalogNotebook is the catalog kernel's notebook, below the user's JupyterLab folder.
const CatalogNotebook = "chemotion-tools.ipynb"

// Catalog gives access to chemotion_api's MCP tool catalog (chemotion_api.mcp.catalog, release 402.1.0
// and later): the tool list and the Python source a tool call renders to. It runs in a kernel of its
// own that has the release imported but never logs in and never runs a snippet, like the Checker:
// a snippet in the Chemotion kernel must not be able to change what a tool renders. Its method set
// matches chemmcp.Source after a small adapter (ListTools/RenderTool).
type Catalog struct {
	client *jupyter.Client
	path   string // the notebook whose kernel hosts the catalog
	opts   kernel.Options

	mu sync.Mutex
	rt *kernel.Runtime
}

// NewCatalog makes a Catalog on folder/CatalogNotebook of client's server (folder: the user's
// JupyterLab folder). opts names the release (Tag, Root) as the Chemotion runtime gets them. The
// kernel starts with the first call and installs the release when the server does not have it.
func NewCatalog(client *jupyter.Client, folder string, opts kernel.Options) *Catalog {
	path := CatalogNotebook
	if folder != "" {
		path = folder + "/" + CatalogNotebook
	}
	return &Catalog{client: client, path: path, opts: opts}
}

// Tools lists every tool of the release's catalog (minimum and extended). kernel.ErrNoCatalog when
// the release has none.
func (c *Catalog) Tools(ctx context.Context) ([]kernel.MCPTool, error) {
	rt, err := c.runtime(ctx)
	if err != nil {
		return nil, err
	}
	tools, err := rt.MCPTools(ctx)
	c.drop(ctx, rt, err)
	return tools, err
}

// Render renders a tool call into Python source (nothing runs). A *kernel.ToolError for an unknown
// tool or invalid arguments.
func (c *Catalog) Render(ctx context.Context, name string, args map[string]any, extended bool) (string, error) {
	rt, err := c.runtime(ctx)
	if err != nil {
		return "", err
	}
	src, err := rt.MCPRender(ctx, name, args, extended)
	c.drop(ctx, rt, err)
	return src, err
}

// drop forgets rt after a transport failure (a culled or crashed kernel): the next call starts a new
// one. A refusal or failure the kernel answered itself keeps it.
func (c *Catalog) drop(ctx context.Context, rt *kernel.Runtime, err error) {
	var te *kernel.ToolError
	var ce *kernel.CatalogError
	if err == nil || errors.As(err, &te) || errors.As(err, &ce) || errors.Is(err, kernel.ErrNoCatalog) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rt == rt {
		c.rt = nil
		_ = rt.Close(context.WithoutCancel(ctx))
	}
}

func (c *Catalog) runtime(ctx context.Context) (*kernel.Runtime, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rt != nil {
		return c.rt, nil
	}
	if dir := pathpkg.Dir(c.path); dir != "." {
		if err := c.client.EnsureDir(ctx, dir); err != nil {
			return nil, err
		}
	}
	if err := ensureNotebook(ctx, c.client, c.path, "# ChemAssistent's Chemotion tools\n\n"+
		"This kernel only lists and renders the tools of chemotion_api's MCP catalog. It never logs in "+
		"to Chemotion and never runs the assistant's code. It is not meant to be edited."); err != nil {
		return nil, err
	}
	id, err := c.client.Session(ctx, c.path)
	if err != nil {
		return nil, err
	}
	c.rt = kernel.New(&kernelAdapter{client: c.client, id: id, notebook: c.path}, c.opts)
	return c.rt, nil
}

// Close shuts the catalog kernel down.
func (c *Catalog) Close(ctx context.Context) error {
	c.mu.Lock()
	rt := c.rt
	c.rt = nil
	c.mu.Unlock()
	if rt == nil {
		return nil
	}
	return rt.Close(ctx)
}

// Source is the Catalog as a chemmcp.Source (the tool cache and the agent's Chemotion tools use it).
func (c *Catalog) Source() chemmcp.Source { return catalogSource{c} }

type catalogSource struct{ c *Catalog }

func (s catalogSource) ListTools(ctx context.Context) ([]chemmcp.Tool, error) {
	list, err := s.c.Tools(ctx)
	if err != nil {
		return nil, err
	}
	tools := make([]chemmcp.Tool, len(list))
	for i, t := range list {
		tools[i] = chemmcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema,
			Effect: t.Effect, Extended: t.Extended}
	}
	return tools, nil
}

// Close shuts the catalog kernel down.
func (s catalogSource) Close(ctx context.Context) error { return s.c.Close(ctx) }

func (s catalogSource) RenderTool(ctx context.Context, name string, args map[string]any, extended bool) (string, error) {
	return s.c.Render(ctx, name, args, extended)
}
