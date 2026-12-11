package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
)

func TestChemotionTool(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}}
	for effect, suffix := range map[string]string{
		"read":        " (Reads only.)",
		"write":       " (Changes data; the user confirms.)",
		"destructive": " (Deletes or transfers data; the user always confirms; pass confirm: true.)",
	} {
		def := ChemotionTool(chemmcp.Tool{Name: "x", Description: "Does x.", InputSchema: schema, Effect: effect})
		fn := def["function"].(obj)
		if def["type"] != "function" || fn["name"] != "chemotion_x" || fn["description"] != "Does x."+suffix {
			t.Fatalf("%s: %v", effect, def)
		}
		a, _ := json.Marshal(fn["parameters"])
		b, _ := json.Marshal(schema)
		if string(a) != string(b) {
			t.Fatal("parameters differ")
		}
	}
}

func TestChemotionMCPNoteOnlyWhenSet(t *testing.T) {
	for _, headless := range []bool{false, true} {
		for _, mode := range []string{"off", "readonly", "always"} {
			plain := ExecutePythonTool(mode, headless)["function"].(obj)["description"].(string)
			var withNote string
			for _, tl := range BuildTools(Options{Mode: mode, Headless: headless, ChemotionMCP: true}) {
				if tl["function"].(obj)["name"] == "execute_python" {
					withNote = tl["function"].(obj)["description"].(string)
				}
			}
			if withNote != plain+ChemotionMCPNote || !strings.HasSuffix(withNote, "try `chemotion_find_operation` first.") {
				t.Fatalf("%s/%v: %q", mode, headless, withNote)
			}
			for _, tl := range BuildTools(Options{Mode: mode, Headless: headless}) {
				if tl["function"].(obj)["name"] == "execute_python" && tl["function"].(obj)["description"] != plain {
					t.Fatal("note without the flag")
				}
			}
		}
	}
}
