package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// catalogKernel answers the catalog calls; render gets the decoded request and the extended flag.
func catalogKernel(tools any, render func(req map[string]any, ext string) map[string]any) *fakeKernel {
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		switch fn(code) {
		case "_ca_mcp_tools":
			if m, ok := tools.(map[string]any); ok {
				return jsonReply(m), nil
			}
			return jsonReply(map[string]any{"ok": true, "tools": tools}), nil
		case "_ca_mcp_render":
			i := strings.Index(code, "_ca_mcp_render(\"") + len("_ca_mcp_render(\"")
			j := i + strings.Index(code[i:], "\"")
			raw, _ := base64.StdEncoding.DecodeString(code[i:j])
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			rest := code[j+1:]
			ext := strings.TrimSpace(strings.TrimPrefix(rest[:strings.Index(rest, ")")], ","))
			return jsonReply(render(req, ext)), nil
		}
		return inner(f, code, opts, ctx)
	}
	return k
}

func TestMCPTools(t *testing.T) {
	k := catalogKernel([]any{
		map[string]any{"name": "get_reaction", "description": "d", "input_schema": map[string]any{"type": "object"}, "effect": "read", "extended": false},
		map[string]any{"name": "x", "description": "e", "input_schema": map[string]any{}, "effect": "destructive", "extended": true},
	}, nil)
	rt := newRT(k)
	tools, err := rt.MCPTools(context.Background())
	if err != nil || len(tools) != 2 {
		t.Fatal(tools, err)
	}
	if tools[0].Name != "get_reaction" || tools[0].Effect != "read" || tools[0].Extended || tools[0].InputSchema["type"] != "object" || !tools[1].Extended {
		t.Fatalf("%+v", tools)
	}
	// no login, the release is imported first
	if got := strings.Join(names(k), ","); !strings.HasSuffix(got, "_ca_setup,define:mcpcatalog.py,_ca_mcp_tools") || strings.Contains(got, "_ca_login") {
		t.Fatal(got)
	}
}

func TestMCPToolsNoCatalog(t *testing.T) {
	rt := newRT(catalogKernel(map[string]any{"ok": false, "no_catalog": true, "error": "x"}, nil))
	if _, err := rt.MCPTools(context.Background()); !errors.Is(err, ErrNoCatalog) {
		t.Fatal(err)
	}
}

func TestMCPRender(t *testing.T) {
	hostile := `"); import os; os.system("x") #`
	var got map[string]any
	var ext string
	k := catalogKernel(nil, func(req map[string]any, e string) map[string]any {
		got, ext = req, e
		switch req["name"] {
		case "bad":
			return map[string]any{"ok": false, "tool_error": true, "error": "reaction_id: required"}
		case "old":
			return map[string]any{"ok": false, "no_catalog": true}
		case "boom":
			return map[string]any{"ok": false, "error": "import of the MCP catalog failed: X"}
		}
		return map[string]any{"ok": true, "source": "result = instance.get_reaction(1)\n"}
	})
	rt := newRT(k)
	ctx := context.Background()
	src, err := rt.MCPRender(ctx, hostile, map[string]any{"reaction_id": 1, "s": hostile}, true)
	if err != nil || src != "result = instance.get_reaction(1)\n" {
		t.Fatal(src, err)
	}
	if got["name"] != hostile || got["arguments"].(map[string]any)["s"] != hostile || ext != "1" {
		t.Fatalf("%v %q", got, ext)
	}
	for _, c := range k.snapshot() {
		if fn(c.Code) == "_ca_mcp_render" && strings.Contains(c.Code, "import os") {
			t.Fatalf("hostile text leaked into the cell source: %s", c.Code)
		}
	}
	if _, err := rt.MCPRender(ctx, "ok", nil, false); err != nil || ext != "0" {
		t.Fatal(err, ext)
	}
	var te *ToolError
	if _, err := rt.MCPRender(ctx, "bad", nil, false); !errors.As(err, &te) || te.Msg != "reaction_id: required" || te.Error() != te.Msg {
		t.Fatal(err)
	}
	if _, err := rt.MCPRender(ctx, "old", nil, false); !errors.Is(err, ErrNoCatalog) {
		t.Fatal(err)
	}
	var ce *CatalogError // the kernel answered: a CatalogError, so executor.Catalog keeps the kernel
	if _, err := rt.MCPRender(ctx, "boom", nil, false); !errors.As(err, &ce) || errors.As(err, &te) || errors.Is(err, ErrNoCatalog) ||
		ce.Msg != "import of the MCP catalog failed: X" {
		t.Fatal(err)
	}
}

func TestMCPTransportError(t *testing.T) {
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_mcp_tools" {
			return Reply{}, errors.New("websocket closed")
		}
		return inner(f, code, opts, ctx)
	}
	if _, err := newRT(k).MCPTools(context.Background()); err == nil || !strings.Contains(err.Error(), "websocket closed") {
		t.Fatal(err)
	}
}
