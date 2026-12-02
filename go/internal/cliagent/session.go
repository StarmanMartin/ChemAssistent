package cliagent

import (
	"encoding/json"
	"os"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// SessionFile is what the agent hands the bridge for one turn (cli_agent.
// _bridge; mode 0600, in a temp dir of the state folder): where the app
// listens and the conversation's token, what the bridge may read and offer.
// The keys are Python's; Workspace, SkillsDir and HistoryAccess are additions
// of the Go bridge (it has no module globals).
type SessionFile struct {
	Address string `json:"address"`
	Token   string `json:"token"`
	// Session is the conversation's session token; the app checks it.
	Session string `json:"session"`
	AutoRun string `json:"auto_run"`
	// Roots are what read_file/grep/list_files/view_page may read.
	Roots     []string `json:"roots"`
	Developer bool     `json:"developer"`
	// Model is issues.ModelLabel, for report_api_bug.
	Model    string `json:"model"`
	MCPAdmin bool   `json:"mcp_admin"`
	// Vision false leaves view_page out (absent = true).
	Vision *bool `json:"vision,omitempty"`

	Workspace     string `json:"workspace,omitempty"`
	SkillsDir     string `json:"skills_dir,omitempty"`
	HistoryAccess bool   `json:"history_access,omitempty"`
}

// WriteSession writes the file (atomic, 0600).
func WriteSession(path string, s SessionFile) error {
	roots := make([]any, 0, len(s.Roots))
	for _, r := range s.Roots {
		roots = append(roots, r)
	}
	m := map[string]any{
		"address": s.Address, "token": s.Token, "session": s.Session, "auto_run": s.AutoRun, "roots": roots,
		"developer": s.Developer, "model": s.Model, "mcp_admin": s.MCPAdmin,
	}
	if s.Vision != nil {
		m["vision"] = *s.Vision
	}
	if s.Workspace != "" {
		m["workspace"] = s.Workspace
	}
	if s.SkillsDir != "" {
		m["skills_dir"] = s.SkillsDir
	}
	if s.HistoryAccess {
		m["history_access"] = true
	}
	return config.WritePrivateJSON(path, m)
}

// ReadSession reads it.
func ReadSession(path string) (SessionFile, error) {
	var s SessionFile
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	return s, err
}
