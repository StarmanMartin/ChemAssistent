package chemmcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
