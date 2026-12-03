package main

import (
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/setupai"
)

// runSetupAI is `chem-assistent setup-ai`, setup_ai.py for the installers (install.sh and
// install.ps1 run it after copying the files; the key may be asked for on the terminal).
func runSetupAI() int {
	_ = config.EnsureExampleConfig()
	return setupai.Run(setupai.Options{})
}
