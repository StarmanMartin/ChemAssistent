package settingsform

import (
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
)

// The Explorer's "Change to <release>" button needs a configured JupyterLab.
func TestExplorerInstallNeedsJupyter(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	keystoretest.Install(t)
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	if ExplorerInstall() != nil {
		t.Fatal("no JupyterLab configured: the button must stay hidden")
	}
	d := config.Example()
	d.Set("jupyter_url", "http://localhost:8888")
	d.Set("jupyter_token", "t")
	if err := config.SaveRawConfig(d); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	if ExplorerInstall() == nil {
		t.Fatal("JupyterLab configured: the install function is expected")
	}
}
