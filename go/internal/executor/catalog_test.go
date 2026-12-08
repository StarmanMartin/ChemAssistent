package executor

import (
	"context"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
)

// The kernel side is tested in the kernel package (fakeKernel) and live (TestLiveCatalog); here only
// what needs no server.
func TestNewCatalogPathAndClose(t *testing.T) {
	if c := NewCatalog(nil, "work/x", kernel.Options{}); c.path != "work/x/"+CatalogNotebook {
		t.Fatal(c.path)
	}
	if c := NewCatalog(nil, "", kernel.Options{}); c.path != CatalogNotebook {
		t.Fatal(c.path)
	}
	if err := NewCatalog(nil, "", kernel.Options{}).Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
