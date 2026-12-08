package app

import (
	"context"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

// G18: chemotion_api's MCP tools as the agent's tools. The App holds one catalog kernel
// (executor.Catalog, never closed per conversation); a conversation gets the visible tools as an
// agent.ChemotionTools, or none (skill mode: the setting, no catalog in the release, no JupyterLab or
// a listing that failed).

// ChemotionListTimeout bounds the listing of the catalog at a conversation's start (the first one may
// install the release on the server).
var ChemotionListTimeout = 2 * time.Minute

// CatalogHandle is the App's catalog kernel (*executor.Catalog).
type CatalogHandle interface {
	Source() chemmcp.Source
	Close(ctx context.Context) error
}

var _ CatalogHandle = (*executor.Catalog)(nil)

// catalogFor is the app's one catalog, made on first use and again when the JupyterLab settings or the
// release tag change.
func (a *App) catalogFor(cfg config.Config, tag string) CatalogHandle {
	key := strings.Join([]string{cfg.JupyterURL, cfg.JupyterToken, cfg.JupyterPassword, cfg.JupyterFolder, tag,
		boolKey(cfg.JupyterVerifyTLS)}, "\x00")
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.catalog != nil && a.catalogKey == key {
		return a.catalog
	}
	// The old catalog kernel is not closed: its notebook (chemotion-tools.ipynb) is shared by every
	// program on the JupyterLab (headless runs, evals), and closing it would break their calls. It is
	// only dropped here; JupyterLab's culling or the next user of the notebook takes care of it.
	if a.deps.NewCatalog != nil {
		a.catalog = a.deps.NewCatalog(cfg, tag)
	} else {
		wait := time.Duration(cfg.RestartWait) * time.Second
		a.catalog = executor.NewCatalog(jupyter.NewClient(jupyter.OptionsFrom(cfg)), cfg.JupyterFolder,
			kernel.Options{Tag: tag, RestartWait: wait})
	}
	a.catalogKey = key
	return a.catalog
}

func boolKey(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// closeCatalog forgets the catalog at the app's end without shutting its kernel down (shared, see
// catalogFor).
func (a *App) closeCatalog(ctx context.Context) {
	a.mu.Lock()
	a.catalog = nil
	a.mu.Unlock()
}

// chemotionFor is the conversation's Chemotion tools; nil = skill mode.
func (a *App) chemotionFor(cfg config.Config, hasRunner bool) agent.ChemotionTools {
	if cfg.ChemotionTools == "skill" || !hasRunner || !chemmcp.Available(a.deps.Workspace) {
		return nil
	}
	tag := a.installedTag()
	src := a.catalogFor(cfg, tag).Source()
	ctx, cancel := context.WithTimeout(a.ctx, ChemotionListTimeout)
	defer cancel()
	all, err := chemmcp.Tools(ctx, a.deps.Workspace, tag, src)
	if err != nil {
		a.log.Warn("Could not list the Chemotion tools; this conversation uses the skill", "error", err)
		return nil
	}
	visible := chemmcp.Visible(all, cfg.ChemotionExtendedTools)
	if len(visible) == 0 {
		return nil
	}
	return &chemotionCatalog{src: src, all: all, visible: visible, extended: cfg.ChemotionExtendedTools}
}

// chemotionCatalog implements agent.ChemotionTools over the catalog kernel.
type chemotionCatalog struct {
	src      chemmcp.Source
	all      []chemmcp.Tool
	visible  []chemmcp.Tool
	extended bool
}

func (c *chemotionCatalog) Tools() []chemmcp.Tool { return c.visible }

// Render goes through chemmcp.Render, which refuses a tool the setting hides.
func (c *chemotionCatalog) Render(ctx context.Context, name string, args map[string]any) (string, error) {
	return chemmcp.Render(ctx, c.src, c.all, name, args, c.extended)
}

// Chemotion is the conversation's chemotion_ tools; nil in skill mode.
func (c *Conversation) Chemotion() agent.ChemotionTools { return c.chem }
