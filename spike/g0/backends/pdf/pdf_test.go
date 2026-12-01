package pdf

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "../../../../evals/assets/regio-3b.pdf"

var engine *Engine

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "wazero")
	defer os.RemoveAll(dir)
	var err error
	if engine, err = NewWithCache(dir); err != nil {
		panic(err)
	}
	code := m.Run()
	engine.Close()
	os.Exit(code)
}

func open(t *testing.T) *Document {
	t.Helper()
	d, err := engine.Open(sample)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func TestTextPerPage(t *testing.T) {
	d := open(t)
	lines, err := d.Lines()
	if err != nil {
		t.Fatal(err)
	}
	if lines[0] != "--- page 1 of 1 ---" || !strings.Contains(strings.Join(lines, "\n"), "Compound 3b: pale yellow solid") {
		t.Fatalf("%q", lines)
	}
}

func TestRenderRegions(t *testing.T) {
	d := open(t)
	for region := range Regions {
		img, err := d.Render(1, region)
		if err != nil {
			t.Fatalf("%s: %v", region, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil || cfg.Width != img.Width || cfg.Height != img.Height {
			t.Fatalf("%s: %v %v", region, cfg, err)
		}
		if side := max(img.Width, img.Height); side > ImageMaxSide || side < ImageMaxSide-2 {
			t.Fatalf("%s: %dx%d, longer side must be %d", region, img.Width, img.Height, ImageMaxSide)
		}
	}
	full, _ := d.Render(1, "full")
	top, _ := d.Render(1, "top")
	if top.Height >= full.Height {
		t.Fatalf("top %dx%d vs full %dx%d", top.Width, top.Height, full.Width, full.Height)
	}
}

func TestErrors(t *testing.T) {
	d := open(t)
	var de *DocumentError
	if _, err := d.Render(1, "middle"); !errors.As(err, &de) {
		t.Fatal(err)
	}
	if _, err := d.Render(2, "full"); !errors.As(err, &de) || !strings.Contains(err.Error(), "page 2 does not exist") {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(bad, []byte("not a pdf"), 0o600)
	if _, err := engine.Open(bad); !errors.As(err, &de) {
		t.Fatalf("broken file: %v", err)
	}
}
