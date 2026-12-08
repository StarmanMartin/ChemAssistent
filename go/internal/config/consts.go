// Package config is the app's settings: ~/.config/chem-assistent/config.json
// (Windows: %APPDATA%), with the secrets in the system keyring when there is
// one (package keystore). A port of config.py that shares its file format
// with the Python app (owner decision D6): what this package writes, config.py
// reads to the same values, and the reverse; unknown keys survive and keep
// their order.
package config

import "regexp"

// The KIT KI-Toolbox (Open WebUI, OpenAI-compatible) is the default AI endpoint.
const (
	KIToolboxURL   = "https://ki-toolbox.scc.kit.edu/api/v1"
	DefaultAIModel = "alias.complex-local"
	// DefaultHotkey: pressed twice, opens the prompt from anywhere (GTK accelerator syntax; "" = off).
	DefaultHotkey = "<Control>space"
	// DefaultJupyterFolder: every conversation gets <jupyter_folder>/<conversation id> there.
	DefaultJupyterFolder = "ChemAssistent"
	// OllamaURL is Ollama's OpenAI-compatible endpoint.
	OllamaURL = "http://localhost:11434/v1"
	// GeminiURL is the Gemini API's OpenAI-compatible endpoint (key from Google AI Studio).
	GeminiURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	// AITokenEnv is used when ai_token is empty (older installs put the key there).
	AITokenEnv = "KI_TOOLBOX_API_KEY"
	// GeminiTokenEnv is used when gemini_token is empty (the variable Google's SDKs read).
	GeminiTokenEnv = "GEMINI_API_KEY"
	// PasswordEnv overrides the Chemotion password.
	PasswordEnv = "CHEMOTION_PASSWORD"

	// SecretStoreKey/KeyringMarker: config.json has the secrets empty plus
	// "secret_store": "keyring" when they live in the keyring.
	SecretStoreKey = "secret_store"
	KeyringMarker  = "keyring"

	DefaultExecutionTimeout = 300
	DefaultPromptWidth      = 640
	// DefaultRestartWait is the T3 setting restart_wait: how long (seconds) a
	// snippet's kernel gets to restart after an interrupt (default 15).
	DefaultRestartWait = 15
)

// AutoRunModes are the values of auto_run: off (every snippet waits for
// Run/Reject), readonly (read-only snippets run automatically), always.
var AutoRunModes = []string{"off", "readonly", "always"}

// AutoRunLabels name them in the menus.
var AutoRunLabels = map[string]string{
	"off":      "Ask before every run",
	"readonly": "Auto-run read-only code",
	"always":   "Auto-run everything",
}

// Agents are the values of the key agent: the built-in one against an
// OpenAI-compatible API, Google's Gemini API or a local Ollama, or a CLI agent.
var Agents = []string{"api", "gemini", "ollama", "claude", "codex"}

// AgentLabels name the agents in the settings.
var AgentLabels = map[string]string{
	"api":    "Built-in agent · OpenAI-compatible API",
	"gemini": "Built-in agent · Google Gemini API",
	"ollama": "Built-in agent · Ollama (local)",
	"claude": "Claude Code CLI",
	"codex":  "Codex CLI",
}

// AgentShort is how the prompt and the conversation header name them.
var AgentShort = map[string]string{"api": "Model", "gemini": "Gemini", "ollama": "Ollama", "claude": "Claude Code", "codex": "Codex"}

// CLIAgents are the agents that run a command-line program.
var CLIAgents = []string{"claude", "codex"}

// AgentKeys are the config keys of an agent (url, token, model, command; "" = none).
type AgentKeys struct{ URL, Token, Model, Command string }

// AgentKeysOf per agent; LoadConfig puts the chosen one's values into Config.AIURL etc.
var AgentKeysOf = map[string]AgentKeys{
	"api":    {URL: "ai_url", Token: "ai_token", Model: "ai_model"},
	"gemini": {URL: "gemini_url", Token: "gemini_token", Model: "gemini_model"},
	"ollama": {URL: "ollama_url", Model: "ollama_model"},
	"claude": {Command: "claude_command", Model: "claude_model"},
	"codex":  {Command: "codex_command", Model: "codex_model"},
}

// CLIModels are model names the CLIs accept ("" = the CLI's default model).
var CLIModels = map[string][]string{"claude": {"", "opus", "sonnet", "haiku"}, "codex": {""}}

// TokenEnvs is per agent with a token the environment variable used when it is empty.
var TokenEnvs = map[string]string{"api": AITokenEnv, "gemini": GeminiTokenEnv}

// SecretKeys are the settings that are secrets (in this order), with the label
// the keyring shows. chemotion_token (owner decision D2: the ELN API token,
// tried before the user and password) is new; config.py does not know it yet.
var SecretKeys = []string{"password", "chemotion_token", "ai_token", "gemini_token", "jupyter_token", "jupyter_password", "github_token"}

// SecretLabels are the keyring labels ("ChemAssistent: <label>").
var SecretLabels = map[string]string{
	"password":         "Chemotion password",
	"chemotion_token":  "Chemotion API token",
	"ai_token":         "AI API token",
	"gemini_token":     "Gemini API key",
	"jupyter_token":    "JupyterLab token",
	"jupyter_password": "JupyterLab password",
	"github_token":     "GitHub token",
}

// IsSecretKey reports whether key is one of SecretKeys.
func IsSecretKey(key string) bool {
	_, ok := SecretLabels[key]
	return ok
}

// LegacyModels maps ai_model ids of the opencode era ("<provider>/<model>") to KI-Toolbox ids.
var LegacyModels = map[string]string{
	"complex-local":    "alias.complex-local",
	"medium-local":     "alias.medium-local",
	"simple-local":     "alias.simple-local",
	"complex-gpt":      "alias.complex-gpt",
	"medium-gpt":       "alias.medium-gpt",
	"simple-gpt":       "alias.simple-gpt",
	"claude-opus-5":    "google.claude-opus-5",
	"claude-sonnet-5":  "google.claude-sonnet-5",
	"gemini-3.8-flash": "google.gemini-3.8-flash",
}

// MCPNamePattern is the valid name of an MCP server.
var MCPNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ExampleURL is the placeholder URL of a fresh config.json (never a valid server).
const ExampleURL = "https://chemotion.example.com"

// Example is the config.json of a fresh install, and the defaults under every
// read: the order of its keys is the order a saved file has (config.py's
// EXAMPLE; chemotion_token and restart_wait are new at the end).
func Example() *Map {
	return MapOf(
		"url", ExampleURL,
		"user", "",
		"password", "",
		"verify_tls", true,
		"ai_url", KIToolboxURL,
		"ai_token", "",
		"ai_model", DefaultAIModel,
		"execution_timeout", DefaultExecutionTimeout,
		"prompt_width", DefaultPromptWidth,
		"hotkey", DefaultHotkey,
		"auto_run", "off",
		"jupyter_url", "",
		"jupyter_token", "",
		"jupyter_password", "",
		"jupyter_folder", DefaultJupyterFolder,
		"jupyter_verify_tls", true,
		"agent", "api",
		"gemini_url", GeminiURL,
		"gemini_token", "",
		"gemini_model", "",
		"ollama_url", OllamaURL,
		"ollama_model", "",
		"claude_command", "claude",
		"claude_model", "",
		"codex_command", "codex",
		"codex_model", "",
		"developer_mode", false,
		"github_token", "",
		"history_access", false,
		"training_data", false,
		"mcp_servers", []any{},
		"use_keyring", true,
		"chemotion_token", "",
		"restart_wait", DefaultRestartWait,
		"chemotion_tools", "auto",
		"chemotion_extended_tools", false,
	)
}
