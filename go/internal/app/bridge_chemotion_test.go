package app

import (
	"context"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
)

type bridgeCat struct{}

func (bridgeCat) Tools() []chemmcp.Tool {
	return []chemmcp.Tool{{Name: "get_sample", Description: "Get.", Effect: "read"},
		{Name: "delete_sample", Description: "Delete.", Effect: "destructive"}}
}

func (bridgeCat) Render(ctx context.Context, name string, args map[string]any) (string, error) {
	if name == "delete_sample" && args["confirm"] != true {
		return "", context.DeadlineExceeded
	}
	return "result = " + name + "\n", nil
}

type recExec struct {
	call                      agent.ChemotionCall
	ok                        bool
	purpose, code, target, to string
}

func (r *recExec) Execute(ctx context.Context, purpose, code, target, tool string) string {
	r.call, r.ok = agent.ChemotionCallFrom(ctx)
	r.purpose, r.code, r.target, r.to = purpose, code, target, tool
	return "ran"
}

func TestBridgeChemotionCall(t *testing.T) {
	ex := &recExec{}
	got := callChemotionJSON(context.Background(), bridgeCat{}, ex, "chemotion_get_sample", `{"id": 3}`)
	if got != "ran" || !ex.ok || ex.target != "chemotion" || ex.to != "chemotion_get_sample" || ex.code != "result = get_sample\n" ||
		ex.call.Name != "get_sample" || ex.call.Effect != "read" || ex.call.Arguments["id"] != float64(3) || ex.call.Raw != `{"id": 3}` {
		t.Fatalf("call: %q %+v", got, ex)
	}
	// a refused render: the answer, no card
	ex = &recExec{}
	got = callChemotionJSON(context.Background(), bridgeCat{}, ex, "chemotion_delete_sample", `{}`)
	if !strings.HasPrefix(got, "Error: ") || ex.code != "" {
		t.Fatalf("refused: %q %+v", got, ex)
	}
	if got := callChemotionJSON(context.Background(), bridgeCat{}, ex, "chemotion_nope", `{}`); !strings.Contains(got, "There is no tool chemotion_nope") {
		t.Fatalf("unknown: %q", got)
	}
	if got := callChemotionJSON(context.Background(), bridgeCat{}, ex, "chemotion_get_sample", `[1]`); !strings.HasPrefix(got, "Error: ") {
		t.Fatalf("bad arguments: %q", got)
	}
}

func TestChemotionBridgeTools(t *testing.T) {
	list := chemotionBridgeTools(bridgeCat{})
	if len(list) != 2 || list[0]["name"] != "chemotion_get_sample" || list[1]["name"] != "chemotion_delete_sample" {
		t.Fatalf("list: %+v", list)
	}
	if list[0]["annotations"].(map[string]any)["readOnlyHint"] != true || list[1]["annotations"].(map[string]any)["readOnlyHint"] != false {
		t.Fatalf("annotations: %+v", list)
	}
	if len(chemotionBridgeTools(nil)) != 0 {
		t.Fatal("nil catalog lists tools")
	}
}
