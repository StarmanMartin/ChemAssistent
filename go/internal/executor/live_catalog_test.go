package executor

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

// TestLiveCatalog needs only CHEMASSISTENT_JUPYTER=1 (+ _URL, _TOKEN_FILE): no ELN login. The release
// is CHEMASSISTENT_CATALOG_TAG (default v402.1.0); the kernel's Python must be 3.14 and may install
// from PyPI.
func TestLiveCatalog(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 for the live test")
	}
	token := strings.TrimSpace(string(readFileOr(t, "CHEMASSISTENT_JUPYTER_TOKEN_FILE", "")))
	folder := "go-tests/catalog-" + time.Now().Format("150405.000000")
	client := jupyter.NewClient(jupyter.Options{URL: getenv("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899"), Token: token, VerifyTLS: true})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	tag := getenv("CHEMASSISTENT_CATALOG_TAG", "v402.1.0")
	cat := NewCatalog(client, folder, kernel.Options{Tag: tag}) // the first call installs the release (pip --target)
	t.Cleanup(func() {
		_ = cat.Close(context.Background())
		cleanup(config.Config{JupyterURL: getenv("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899"), JupyterToken: token,
			JupyterFolder: folder, JupyterVerifyTLS: true})
	})

	if tag == "v402.0.1" {
		if _, err := cat.Tools(ctx); !errors.Is(err, kernel.ErrNoCatalog) {
			t.Fatalf("v402.0.1 must have no catalog: %v", err)
		}
		return
	}

	tools, err := cat.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	minimum, extended := 0, 0
	for _, tl := range tools {
		if tl.Extended {
			extended++
		} else {
			minimum++
		}
		switch tl.Effect {
		case "read", "write", "destructive":
		default:
			t.Errorf("%s: effect %q", tl.Name, tl.Effect)
		}
		if tl.Name == "" || tl.Description == "" || tl.InputSchema == nil {
			t.Errorf("incomplete tool %+v", tl)
		}
	}
	t.Logf("tools: %d minimum, %d extended", minimum, extended)
	if minimum < 71 || extended < 29 {
		t.Fatalf("expected at least 71 minimum and 29 extended tools, got %d and %d", minimum, extended)
	}

	src, err := cat.Render(ctx, "get_reaction", map[string]any{"id": 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("get_reaction source:\n%s", src)
	if !strings.Contains(src, "instance.get_reaction(") {
		t.Fatalf("unexpected source: %s", src)
	}
	rt, _ := cat.runtime(ctx)
	if err := rt.CheckCode(ctx, src); err != nil {
		t.Fatalf("the source does not parse: %v\n%s", err, src)
	}

	var te *kernel.ToolError
	if _, err := cat.Render(ctx, "get_reaction", map[string]any{"id": "x"}, false); !errors.As(err, &te) {
		t.Fatalf("invalid argument: want *ToolError, got %v", err)
	} else {
		t.Logf("invalid argument: %v", te)
	}
	if _, err := cat.Render(ctx, "no_such_tool", nil, false); !errors.As(err, &te) {
		t.Fatalf("unknown tool: %v", err)
	}
	// an extended tool is unknown while the extended ones are off
	var ext string
	for _, tl := range tools {
		if tl.Extended {
			ext = tl.Name
			break
		}
	}
	if _, err := cat.Render(ctx, ext, map[string]any{}, false); !errors.As(err, &te) {
		t.Fatalf("extended tool %s while off: %v", ext, err)
	}
	// a ToolError keeps the kernel: no restart needed for the next call
	if _, err := cat.Render(ctx, "get_reaction", map[string]any{"id": 2}, false); err != nil {
		t.Fatal(err)
	}
}
