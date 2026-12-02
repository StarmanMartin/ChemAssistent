package settingsform

import (
	"context"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// ExplorerInstall is the Explorer's "Change to <release>" (ui.Options.Install): it installs the release on
// the Jupyter server with the saved config, as the settings' Install does; the Explorer then refreshes.
// nil while no JupyterLab is configured: the button stays hidden. Call it on the UI thread (it reads the
// raw config without the keyring); the function it returns runs in a goroutine and reads the config fresh.
func ExplorerInstall() func(release string) (bool, string) {
	raw := config.ReadRawConfig(config.Options{NoSecrets: true, MainThread: true})
	if strings.TrimSpace(raw.Map.Str("jupyter_url")) == "" {
		return nil
	}
	return InstallSaved
}

// InstallSaved installs a release with the saved config (a goroutine: it takes a minute).
func InstallSaved(release string) (bool, string) {
	cfg, err := config.LoadConfig(config.Options{KeyringOptional: true})
	if err != nil {
		return false, "Installing " + release + " failed: " + err.Error()
	}
	return Install(context.Background(), InstallOptions{Config: cfg, Tag: release})
}
