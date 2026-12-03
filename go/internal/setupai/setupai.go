// Package setupai is setup_ai.py: the installers' step that sets up the AI endpoint in the app config.
//
// It fills a missing ai_url/ai_model with the KIT KI-Toolbox defaults (and turns an opencode-era model id
// like ki-toolbox/complex-local into alias.complex-local; ReadRawConfig does both). If the config has no
// ai_token yet, it takes KI_TOOLBOX_API_KEY from the environment (where older installs put it) or asks
// for the key on a terminal. Other agents (config key "agent") keep their settings: Gemini has its key
// from the settings or GEMINI_API_KEY, Ollama, Claude Code and Codex need none. Saving moves the
// passwords and tokens into the system keyring when there is one. It never saves while the keyring
// problem is set (saving would delete the secrets it could not read).
package setupai

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// Options of Run; the zero value is the real program (terminal, environment, standard output).
type Options struct {
	// Out gets the messages (default os.Stdout).
	Out io.Writer
	// Getenv reads the environment (default os.Getenv).
	Getenv func(string) string
	// Interactive says whether the key may be asked for; Ask reads it (hidden input) after printing
	// the prompt. Defaults: stdin is a terminal, ReadSecret on stdin.
	Interactive *bool
	Ask         func(prompt string) (string, error)
}

// Run is setup_ai.main; it returns the exit code (always 0: the installer goes on after a problem).
func Run(o Options) int {
	out := o.Out
	if out == nil {
		out = os.Stdout
	}
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	interactive := IsTerminal()
	if o.Interactive != nil {
		interactive = *o.Interactive
	}
	ask := o.Ask
	if ask == nil {
		ask = ReadSecret
	}
	say := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	data := config.ReadRawConfig(config.Options{}) // fills the defaults and migrates the model id
	if data.KeyringProblem != "" {
		// Saving the secrets it could not read would delete them.
		say("Warning: could not read the system keyring (is it locked?); left the config as it is.")
		return 0
	}
	save := func() bool {
		if err := config.SaveRawConfig(data.Map); err != nil {
			say("Warning: could not save the config: %v", err)
			return false
		}
		return true
	}
	agent := config.AgentOf(data.Map)
	if agent != "api" {
		if save() {
			if config.AgentKeysOf[agent].Token == "" {
				say("Agent: %s; no API token needed.", config.AgentLabels[agent])
			} else if config.AgentToken(data.Map, agent) == "" {
				say("Warning: Agent %s has no API key. Enter it in ChemAssistent Settings.", config.AgentLabels[agent])
			}
			say("Passwords and tokens are saved in: %s", config.StorageLocation())
		}
		return 0
	}
	switch env := strings.TrimSpace(getenv(config.AITokenEnv)); {
	case strings.TrimSpace(data.Str("ai_token")) != "":
		say("AI token already set.")
	case env != "":
		data.Set("ai_token", env)
		say("Took the AI token from %s.", config.AITokenEnv)
	case interactive && strings.TrimRight(data.Str("ai_url"), "/") == config.KIToolboxURL:
		host := config.KIToolboxURL
		if i := strings.Index(host, "/api"); i >= 0 {
			host = host[:i]
		}
		key, err := ask(fmt.Sprintf("Enter your KI-Toolbox API key (%s), or leave it empty to skip: ", host))
		if err == nil && strings.TrimSpace(key) != "" {
			data.Set("ai_token", strings.TrimSpace(key))
		}
	}
	if !save() {
		return 0
	}
	say("Passwords and tokens are saved in: %s", config.StorageLocation())
	if strings.TrimSpace(data.Str("ai_token")) == "" {
		say("Warning: no AI token set. Enter it in ChemAssistent Settings (API token).")
	}
	return 0
}
