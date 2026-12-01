package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultJupyterURL = "http://localhost:8899"

// jupyterToken reads the token from CHEMASSISTENT_JUPYTER_TOKEN or the token file
// (never printed).
func jupyterToken() (string, error) {
	if t := os.Getenv("CHEMASSISTENT_JUPYTER_TOKEN"); t != "" {
		return t, nil
	}
	file := os.Getenv("CHEMASSISTENT_JUPYTER_TOKEN_FILE")
	if file == "" {
		file = "/home/martin/Deveolop/KIT/ChemAssistent/dev/g0/jupyter-token"
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("no Jupyter token: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func jupyterURL() string {
	if u := os.Getenv("CHEMASSISTENT_JUPYTER_URL"); u != "" {
		return u
	}
	return defaultJupyterURL
}

// loadELN: token from CHEMASSISTENT_ELN_TOKEN if set, else user/password from
// the chemotionapi test config (CHEMASSISTENT_ELN_CONFIG). url may be overridden.
func loadELN() (ELN, error) {
	file := os.Getenv("CHEMASSISTENT_ELN_CONFIG")
	if file == "" {
		home, _ := os.UserHomeDir()
		file = filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json")
	}
	eln := ELN{VerifyTLS: true}
	b, err := os.ReadFile(file)
	if err == nil {
		var c struct {
			URL  string `json:"ELN_URL"`
			User string `json:"ELN_USER"`
			Pass string `json:"ELN_PASS"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return eln, err
		}
		eln.URL, eln.User, eln.Password = c.URL, c.User, c.Pass
	} else if os.Getenv("CHEMASSISTENT_ELN_TOKEN") == "" {
		return eln, fmt.Errorf("no ELN login: %w", err)
	}
	if u := os.Getenv("CHEMASSISTENT_ELN_URL"); u != "" {
		eln.URL = u
	}
	if t := os.Getenv("CHEMASSISTENT_ELN_TOKEN"); t != "" {
		eln.Token, eln.User, eln.Password = t, "", ""
	}
	if eln.URL == "" {
		return eln, fmt.Errorf("no ELN URL")
	}
	// the kernel runs on the Jupyter host; here that is the same machine
	eln.URL = strings.Replace(eln.URL, "127.0.0.1", "localhost", 1)
	return eln, nil
}

func (e ELN) loginKind() string {
	if e.Token != "" {
		return "token"
	}
	return "user/password"
}
