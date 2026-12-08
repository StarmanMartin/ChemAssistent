// Package chemmcp holds chemotion_api's MCP tool catalog (chemotion_api/mcp, from release v402.1.0
// on) as the app uses it: the list of tools with their schemas and the Python source a tool call
// renders. The catalog is served from a Jupyter kernel (the Source interface; the app adapts
// executor.Catalog), so there is no MCP SDK here and no local Python (dev/mcp-roadmap.md, G17).
// The package is GTK-free and imports neither kernel nor executor.
package chemmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// CacheName is the tool cache inside the workspace (not under chemotionapi/, which provisioning
// replaces).
const CacheName = "chemotion-mcp-tools.json"

// Effect values of a Tool.
const (
	EffectRead        = "read"
	EffectWrite       = "write"
	EffectDestructive = "destructive"
)

// Tool is one catalog entry. Extended tools are only offered when the "Extended Chemotion tools"
// setting is on.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
	Effect      string         `json:"effect"`
	Extended    bool           `json:"extended"`
}

// Source serves the catalog, normally a kernel.
type Source interface {
	ListTools(ctx context.Context) ([]Tool, error)
	RenderTool(ctx context.Context, name string, args map[string]any, extended bool) (string, error)
}

// Marker is the file of the workspace that says the installed release has the MCP catalog: the
// workspace keeps only the release's skills/ and docs/ (kernel.ProvisionWorkspace), and releases
// with the catalog ship its tool list in docs/mcp/ (chemotion_api v402.1.0 and later).
var Marker = filepath.Join("chemotionapi", "docs", "mcp", "min_tools.json")

// Available reports whether the workspace's chemotion_api release has an MCP catalog.
func Available(workspace string) bool {
	info, err := os.Stat(filepath.Join(workspace, Marker))
	return err == nil && info.Mode().IsRegular()
}

type cacheFile struct {
	Tag   string `json:"tag"`
	Tools []Tool `json:"tools"`
}

// Tools returns the catalog of release tag: from the workspace cache when it was written for the
// same tag, else from src (and the cache is rewritten). A corrupt cache is ignored. A failed
// cache write does not fail the call.
func Tools(ctx context.Context, workspace, tag string, src Source) ([]Tool, error) {
	file := filepath.Join(workspace, CacheName)
	if tag != "" {
		if raw, err := os.ReadFile(file); err == nil {
			var c cacheFile
			if json.Unmarshal(raw, &c) == nil && c.Tag == tag && c.Tools != nil {
				return c.Tools, nil
			}
		}
	}
	tools, err := src.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	if tag != "" {
		_ = writeCache(file, cacheFile{Tag: tag, Tools: tools})
	}
	return tools, nil
}

func writeCache(file string, c cacheFile) error {
	if c.Tools == nil {
		c.Tools = []Tool{}
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".chemotion-mcp-tools-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o644)
	}
	if werr == nil {
		werr = paths.Replace(name, file)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// Visible is the part of tools the agent may use: the minimum tools always, the extended ones
// only when extended is on.
func Visible(tools []Tool, extended bool) []Tool {
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		if extended || !t.Extended {
			out = append(out, t)
		}
	}
	return out
}

// Find looks a tool up by name.
func Find(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// Render asks src for the Python source of a tool call. A tool that is not in Visible(tools,
// extended) is refused before the Source is asked.
func Render(ctx context.Context, src Source, tools []Tool, name string, args map[string]any, extended bool) (string, error) {
	t, ok := Find(tools, name)
	if !ok {
		return "", fmt.Errorf("%q is not a Chemotion tool", name)
	}
	if t.Extended && !extended {
		return "", fmt.Errorf("%s is an extended Chemotion tool; switch on Extended Chemotion tools in the settings", name)
	}
	return src.RenderTool(ctx, name, args, extended)
}

// Counts returns how many minimum and how many extended tools there are.
func Counts(tools []Tool) (minimum, extended int) {
	for _, t := range tools {
		if t.Extended {
			extended++
		} else {
			minimum++
		}
	}
	return
}
