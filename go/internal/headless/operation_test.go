package headless

import (
	"context"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
)

// G19: a run_*_operation call reports the operation as `tool` and the wrapper as `operation_via`.
func TestChemotionFieldsOfAnOperationCall(t *testing.T) {
	ctx := agent.WithChemotionCall(context.Background(), agent.ChemotionCall{Name: "run_write_operation",
		Operation: "update_sample", Effect: "write", Arguments: map[string]any{"operation": "update_sample"}})
	name, _, effect, via := chemotionFields(ctx)
	if name != "update_sample" || effect != "write" || via != "run_write_operation" {
		t.Fatalf("%v %v %v", name, effect, via)
	}
	name, _, _, via = chemotionFields(agent.WithChemotionCall(context.Background(), agent.ChemotionCall{Name: "get_sample"}))
	if name != "get_sample" || via != nil {
		t.Fatalf("%v %v", name, via)
	}
	if n, _, _, v := chemotionFields(context.Background()); n != nil || v != nil {
		t.Fatalf("plain call: %v %v", n, v)
	}
}
