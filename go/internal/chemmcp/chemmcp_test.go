package chemmcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type fake struct {
	tools        []Tool
	listCalls    int
	renderCalls  int
	err          error
	lastExtended bool
}

func (f *fake) ListTools(context.Context) ([]Tool, error) {
	f.listCalls++
	return f.tools, f.err
}

func (f *fake) RenderTool(_ context.Context, name string, _ map[string]any, ext bool) (string, error) {
	f.renderCalls++
	f.lastExtended = ext
	return "instance." + name + "()", f.err
}

func sample() []Tool {
	return []Tool{
		{Name: "get_reaction", Effect: EffectRead, InputSchema: map[string]any{"type": "object"}},
		{Name: "delete_all", Effect: EffectDestructive, Extended: true},
		{Name: "create_sample", Effect: EffectWrite},
	}
}

func TestToolsCache(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	f := &fake{tools: sample()}
	got, err := Tools(ctx, ws, "v402.1.0", f)
	if err != nil || len(got) != 3 || f.listCalls != 1 {
		t.Fatalf("miss: %v %d %d", err, len(got), f.listCalls)
	}
	if got[0].Name != "create_sample" {
		t.Errorf("not sorted: %v", got[0].Name)
	}
	if _, err := os.Stat(filepath.Join(ws, CacheName)); err != nil {
		t.Fatal(err)
	}
	got, err = Tools(ctx, ws, "v402.1.0", f)
	if err != nil || len(got) != 3 || f.listCalls != 1 {
		t.Fatalf("hit: %v %d %d", err, len(got), f.listCalls)
	}
	if got[2].InputSchema == nil && got[1].InputSchema == nil && got[0].InputSchema == nil {
		t.Error("schema lost in cache")
	}
	if _, err = Tools(ctx, ws, "v402.2.0", f); err != nil || f.listCalls != 2 {
		t.Fatalf("tag change: %v %d", err, f.listCalls)
	}
	for _, bad := range []string{"{not json", `{"tag":"v402.2.0"}`, ""} {
		if err := os.WriteFile(filepath.Join(ws, CacheName), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		before := f.listCalls
		if _, err = Tools(ctx, ws, "v402.2.0", f); err != nil || f.listCalls != before+1 {
			t.Fatalf("corrupt %q: %v %d", bad, err, f.listCalls)
		}
		before = f.listCalls
		if _, err = Tools(ctx, ws, "v402.2.0", f); err != nil || f.listCalls != before {
			t.Fatalf("rewritten %q: %v", bad, f.listCalls)
		}
	}
}

func TestToolsError(t *testing.T) {
	ws := t.TempDir()
	boom := errors.New("boom")
	f := &fake{err: boom}
	if _, err := Tools(context.Background(), ws, "v1", f); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, CacheName)); err == nil {
		t.Error("cache written after an error")
	}
}

func TestVisibleCounts(t *testing.T) {
	for _, c := range []struct {
		ext  bool
		want int
	}{{false, 2}, {true, 3}} {
		if got := Visible(sample(), c.ext); len(got) != c.want {
			t.Errorf("extended=%v: %d", c.ext, len(got))
		}
	}
	if m, e := Counts(sample()); m != 2 || e != 1 {
		t.Errorf("counts %d %d", m, e)
	}
}

func TestRender(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("tool error")
	cases := []struct {
		name    string
		ext     bool
		srcErr  error
		wantErr string
		calls   int
	}{
		{"get_reaction", false, nil, "", 1},
		{"delete_all", true, nil, "", 1},
		{"delete_all", false, nil, "extended Chemotion tool; switch on Extended Chemotion tools", 0},
		{"nope", true, nil, "not a Chemotion tool", 0},
		{"get_reaction", false, boom, "tool error", 1},
	}
	for _, c := range cases {
		f := &fake{err: c.srcErr}
		out, err := Render(ctx, f, sample(), c.name, nil, c.ext)
		if f.renderCalls != c.calls {
			t.Errorf("%s ext=%v: calls %d", c.name, c.ext, f.renderCalls)
		}
		switch {
		case c.wantErr == "" && (err != nil || !strings.Contains(out, c.name)):
			t.Errorf("%s: %q %v", c.name, out, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: err %v", c.name, err)
		}
		if c.srcErr != nil && !errors.Is(err, boom) {
			t.Errorf("source error not passed through: %v", err)
		}
	}
}

func TestAvailable(t *testing.T) {
	ws := t.TempDir()
	if Available(ws) {
		t.Fatal("empty workspace")
	}
	dir := filepath.Join(ws, "chemotionapi", "docs", "mcp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if Available(ws) {
		t.Fatal("no min_tools.json")
	}
	if err := os.WriteFile(filepath.Join(dir, "min_tools.json"), []byte("#"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Available(ws) {
		t.Fatal("min_tools.json exists")
	}
}

func opsCatalog() []Tool {
	return []Tool{
		{Name: "find_operation", Effect: EffectRead}, {Name: "run_read_operation", Effect: EffectRead},
		{Name: "run_write_operation", Effect: EffectDestructive},
		{Name: "delete_analysis", Effect: EffectDestructive}, {Name: "update_sample", Effect: EffectWrite},
		{Name: "get_sample", Effect: EffectRead}, {Name: "create_wellplate", Effect: EffectWrite},
	}
}

func TestCoreTools(t *testing.T) {
	if len(CoreTools) != 19 || CoreTools[0] != "get_collection" || CoreTools[18] != "run_write_operation" || CoreTools[13] != "create_research_plan" || CoreTools[5] != "create_samples" || CoreTools[11] != "create_reaction" {
		t.Fatalf("core tools: %v", CoreTools)
	}
	if !IsCore("find_operation") || IsCore("delete_analysis") {
		t.Error("IsCore")
	}
}

func TestEffectOf(t *testing.T) {
	cat := opsCatalog()
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"get_sample", nil, EffectRead},
		{"delete_analysis", nil, EffectDestructive},
		{"run_write_operation", map[string]any{"operation": "delete_analysis"}, EffectDestructive},
		{"run_write_operation", map[string]any{"operation": "update_sample"}, EffectWrite},
		{"run_write_operation", map[string]any{"operation": "nope"}, EffectDestructive},
		{"run_write_operation", nil, EffectDestructive},
		{"run_read_operation", map[string]any{"operation": "get_sample"}, EffectRead},
		{"run_read_operation", map[string]any{"operation": "nope"}, EffectRead},
		{"run_read_operation", map[string]any{"operation": "delete_analysis"}, EffectDestructive}, // never lowered
		{"unknown_tool", nil, EffectDestructive},
	}
	for _, c := range cases {
		if got := EffectOf(cat, c.name, c.args); got != c.want {
			t.Errorf("%s %v: %s, want %s", c.name, c.args, got, c.want)
		}
	}
}

func TestFoundNames(t *testing.T) {
	cat := opsCatalog()
	indented := "The code ran successfully.\n\nresult = [\n {\n  \"name\": \"delete_analysis\",\n  \"effect\": \"destructive\",\n  \"description\": \"x\",\n  \"input_schema\": {\"properties\": {\"name\": {\"type\": \"string\"}}}\n },\n {\n  \"name\": \"hidden_tool\",\n  \"effect\": \"read\"\n },\n {\n  \"name\": \"update_sample\"\n },\n {\"name\": \"delete_analysis\"}\n]\n"
	if got := FoundNames(indented, cat); !reflect.DeepEqual(got, []string{"delete_analysis", "update_sample"}) {
		t.Errorf("indented: %v", got)
	}
	compact := `result = [{"name":"create_wellplate","effect":"write"},{"name":"get_sample"}]`
	if got := FoundNames(compact, cat); !reflect.DeepEqual(got, []string{"create_wellplate", "get_sample"}) {
		t.Errorf("compact: %v", got)
	}
	if got := FoundNames("Error: nothing", cat); got != nil {
		t.Errorf("none: %v", got)
	}
}

func TestStandardExtendedVisibleWithoutTheSetting(t *testing.T) {
	cat := []Tool{
		{Name: "get_sample", Effect: EffectRead},
		{Name: "create_samples", Effect: EffectWrite, Extended: true},
		{Name: "create_reaction", Effect: EffectWrite, Extended: true},
		{Name: "delete_all", Effect: EffectDestructive, Extended: true},
	}
	if got := Visible(cat, false); len(got) != 3 || got[1].Name != "create_samples" || got[2].Name != "create_reaction" {
		t.Fatalf("visible: %v", got)
	}
	if got := Visible(cat, true); len(got) != 4 {
		t.Fatalf("visible extended: %v", got)
	}
	if m, e := Counts(cat); m != 3 || e != 1 {
		t.Errorf("counts %d %d", m, e)
	}
	if !IsCore("create_samples") || !IsCore("create_reaction") || !IsCore("create_research_plan") {
		t.Error("core set")
	}
	src := &fake{}
	if _, err := Render(context.Background(), src, cat, "create_samples", nil, false); err != nil || !src.lastExtended {
		t.Errorf("render of a standard tool: %v (extended catalog %v; the kernel refuses it without)", err, src.lastExtended)
	}
	if _, err := Render(context.Background(), src, cat, "get_sample", nil, false); err != nil || src.lastExtended {
		t.Errorf("render of a minimum tool: %v (extended catalog %v)", err, src.lastExtended)
	}
	if _, err := Render(context.Background(), &fake{}, cat, "delete_all", nil, false); err == nil {
		t.Error("render of an extended tool")
	}
}

func TestArgumentsHelp(t *testing.T) {
	tl := Tool{InputSchema: map[string]any{"required": []any{"id"}, "properties": map[string]any{
		"z": map[string]any{"type": "string"}, "id": map[string]any{"type": "integer"}, "a": map[string]any{}}}}
	if got := ArgumentsHelp(tl); got != "id (integer, required), a, z (string)" {
		t.Errorf("%q", got)
	}
	if got := ArgumentsHelp(Tool{}); got != "none" {
		t.Errorf("%q", got)
	}
}
