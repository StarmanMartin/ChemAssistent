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
	"regexp"
	"sort"
	"strings"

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

// StandardExtended (G20, owner D3) are catalog tools marked extended that are visible without the
// "Extended Chemotion tools" setting; they are core tools, since find_operation never lists them
// while the setting is off.
var StandardExtended = []string{"create_samples", "create_reaction"}

func isStandardExtended(name string) bool {
	for _, n := range StandardExtended {
		if n == name {
			return true
		}
	}
	return false
}

// standard reports whether t is offered without the extended setting.
func standard(t Tool) bool { return !t.Extended || isStandardExtended(t.Name) }

// Visible is the part of tools the agent may use: the standard tools always (the minimum ones and
// StandardExtended), the other extended ones only when extended is on.
func Visible(tools []Tool, extended bool) []Tool {
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		if extended || standard(t) {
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
	if !standard(t) && !extended {
		return "", fmt.Errorf("%s is an extended Chemotion tool; switch on Extended Chemotion tools in the settings", name)
	}
	// The kernel's catalog renders only its active tools: a StandardExtended tool needs the extended
	// catalog even when the setting is off (chemotion_api's call() refuses it otherwise).
	return src.RenderTool(ctx, name, args, extended || isStandardExtended(name))
}

// Counts returns how many standard (offered without the setting: the minimum tools and
// StandardExtended) and how many extended tools there are.
func Counts(tools []Tool) (minimum, extended int) {
	for _, t := range tools {
		if !standard(t) {
			extended++
		} else {
			minimum++
		}
	}
	return
}

// ArgumentsHelp lists the arguments of t from its input schema, required ones first, e.g.
// "name (string, required), id (integer)" (G20: appended to a render error so the model can correct the call).
func ArgumentsHelp(t Tool) string {
	props, _ := t.InputSchema["properties"].(map[string]any)
	if len(props) == 0 {
		return "none"
	}
	required := map[string]bool{}
	switch r := t.InputSchema["required"].(type) {
	case []any:
		for _, v := range r {
			if s, ok := v.(string); ok {
				required[s] = true
			}
		}
	case []string:
		for _, s := range r {
			required[s] = true
		}
	}
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if required[names[i]] != required[names[j]] {
			return required[names[i]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names))
	for _, n := range names {
		typ := ""
		if p, ok := props[n].(map[string]any); ok {
			switch v := p["type"].(type) {
			case string:
				typ = v
			case []any:
				var ts []string
				for _, x := range v {
					if s, ok := x.(string); ok {
						ts = append(ts, s)
					}
				}
				typ = strings.Join(ts, "|")
			}
		}
		var tags []string
		if typ != "" {
			tags = append(tags, typ)
		}
		if required[n] {
			tags = append(tags, "required")
		}
		if len(tags) == 0 {
			parts = append(parts, n)
		} else {
			parts = append(parts, n+" ("+strings.Join(tags, ", ")+")")
		}
	}
	return strings.Join(parts, ", ")
}

// CoreTools (G19, owner D1; G20: 19 with create_research_plan and the StandardExtended
// create_samples/create_reaction — find_operation never lists those while the setting is off) are the catalog tools every conversation gets; the rest of the catalog
// is found with find_operation and grows into the tool list on demand. Order = order in the request.
var CoreTools = []string{
	"get_collection", "list_collections", "list_elements", "search_elements", "get_sample", "create_samples",
	"create_collection", "update_collection", "get_analyses", "organize", "get_reaction", "create_reaction",
	"get_research_plan", "create_research_plan", "update_sample", "update_records", "find_operation", "run_read_operation", "run_write_operation",
}

// IsCore reports whether name is one of CoreTools.
func IsCore(name string) bool {
	for _, n := range CoreTools {
		if n == name {
			return true
		}
	}
	return false
}

// Names of the delegating tools: their effect is the effect of the operation in the arguments.
const (
	RunReadOperation  = "run_read_operation"
	RunWriteOperation = "run_write_operation"
)

// EffectOf is the effect of calling name with args. For run_read_operation/run_write_operation it is
// the effect of the operation named in args["operation"]; an unknown operation counts as read for
// run_read_operation and destructive for run_write_operation (the renderer refuses it anyway). Any
// other unknown tool is destructive.
func EffectOf(tools []Tool, name string, args map[string]any) string {
	if name == RunReadOperation || name == RunWriteOperation {
		op, _ := args["operation"].(string)
		if t, ok := Find(tools, op); ok && t.Effect != "" {
			return t.Effect
		}
		if name == RunReadOperation {
			return EffectRead
		}
		return EffectDestructive
	}
	if t, ok := Find(tools, name); ok && t.Effect != "" {
		return t.Effect
	}
	return EffectDestructive
}

var nameValue = regexp.MustCompile(`"name"\s*:\s*"([^"\\]+)"`)

// FoundNames are the names of the visible tools a find_operation answer lists (`"name": "<x>"`, JSON
// indented or compact), in order of appearance, each once.
func FoundNames(answer string, visible []Tool) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range nameValue.FindAllStringSubmatch(answer, -1) {
		n := m[1]
		if seen[n] {
			continue
		}
		if _, ok := Find(visible, n); ok {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
