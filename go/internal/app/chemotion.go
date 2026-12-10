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

// ChemotionWait is how long making a conversation (on the UI thread) waits for the catalog's listing;
// a listing that takes longer goes on in the background and that conversation uses the skill. The
// cache file (chemmcp.Tools) makes later listings instant.
var ChemotionWait = 2 * time.Second

// ChemotionRetry is how long a failed listing is remembered, so a broken catalog is not listed again
// for every new tab.
var ChemotionRetry = 5 * time.Minute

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
	a.catalogFailed = time.Time{}
	a.catalogListing = nil
	a.catalogTools = nil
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
	all := a.listCatalog(tag, src)
	if all == nil {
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

func historyTurns(toolMode bool) int {
	if toolMode {
		return executor.HistoryTurnsToolMode
	}
	return 0
}

// Chemotion is the conversation's chemotion_ tools; nil in skill mode.
func (c *Conversation) Chemotion() agent.ChemotionTools { return c.chem }

// listCatalog is the catalog's tools, nil while they are not known: it starts the listing in the
// background (one at a time, bounded by ChemotionListTimeout, a failure remembered for ChemotionRetry)
// and waits at most ChemotionWait for it, so a slow or hanging catalog kernel never blocks the UI.
func (a *App) listCatalog(tag string, src chemmcp.Source) []chemmcp.Tool {
	a.mu.Lock()
	if a.catalogTools != nil {
		tools := a.catalogTools
		a.mu.Unlock()
		return tools
	}
	if !a.catalogFailed.IsZero() && time.Since(a.catalogFailed) < ChemotionRetry {
		a.mu.Unlock()
		return nil // skill mode until ChemotionRetry has passed
	}
	done := a.catalogListing
	if done == nil {
		done = make(chan struct{})
		a.catalogListing = done
		key := a.catalogKey
		go func() {
			defer close(done)
			ctx, cancel := context.WithTimeout(a.ctx, ChemotionListTimeout)
			defer cancel()
			tools, err := chemmcp.Tools(ctx, a.deps.Workspace, tag, src)
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.catalogKey != key {
				return // the settings or the release changed meanwhile
			}
			a.catalogListing = nil
			if err != nil {
				a.catalogFailed = time.Now()
				a.log.Warn("Could not list the Chemotion tools; conversations use the skill", "error", err)
				return
			}
			a.catalogFailed = time.Time{}
			a.catalogTools = tools
		}()
	}
	a.mu.Unlock()
	select {
	case <-done:
	case <-time.After(ChemotionWait):
		a.log.Info("The Chemotion tools are still being listed; this conversation uses the skill")
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.catalogTools
}
