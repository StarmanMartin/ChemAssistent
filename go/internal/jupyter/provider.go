package jupyter

import (
	"strings"
	"sync"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

// Provider gives the job watcher the bridge of a job's conversation (jobs.Provider; Python's
// Jobs._bridge). Bridges are cached per (conversation, settings, folder).
type Provider struct {
	// LocalDir is a conversation's exchange folder (default history.ExchangeDir).
	LocalDir func(conversation string) string

	mu      sync.Mutex
	bridges map[string]*Bridge
}

// NewProvider makes the provider of the real exchange folders.
func NewProvider() *Provider {
	return &Provider{LocalDir: history.ExchangeDir, bridges: map[string]*Bridge{}}
}

// Bridge checks that JupyterLab is on and that the job's server is the configured one (JupyterError
// otherwise) and returns the bridge with the job's folder and notebook.
func (p *Provider) Bridge(job jobs.Job, cfg config.Config) (jobs.Bridge, error) {
	if !cfg.Jupyter() {
		return nil, &JupyterError{Message: "JupyterLab is off in the settings."}
	}
	folder := job.Folder
	if folder == "" {
		folder = cfg.JupyterFolder + "/" + job.Conversation
	}
	key := strings.Join([]string{job.Conversation, cfg.JupyterURL, cfg.JupyterToken, cfg.JupyterPassword,
		cfg.JupyterFolder, folder, boolText(cfg.JupyterVerifyTLS)}, "\x00")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bridges == nil {
		p.bridges = map[string]*Bridge{}
	}
	b := p.bridges[key]
	if b == nil {
		dir := history.ExchangeDir
		if p.LocalDir != nil {
			dir = p.LocalDir
		}
		b = NewBridge(cfg, job.Conversation, dir(job.Conversation))
		b.folder = folder
		b.notebook = folder + "/" + Notebook
		p.bridges[key] = b
	}
	if b.Client.Base() != job.Server {
		return nil, &JupyterError{Message: "The job runs on " + job.Server + ", but the settings name another JupyterLab."}
	}
	return b, nil
}

func boolText(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

var (
	_ jobs.Provider = (*Provider)(nil)
	_ jobs.Bridge   = (*Bridge)(nil)
	_ jobs.Starter  = (*Bridge)(nil)
)
