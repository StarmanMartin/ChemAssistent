package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Config is the validated settings (config.py's Config).
type Config struct {
	URL string
	// User and Password log in to Chemotion; with a ChemotionToken they are
	// only the fallback (owner decision D2).
	User     string
	Password string
	// ChemotionToken is the ELN API token (secret key chemotion_token): used
	// first, the user and password only when it is empty.
	ChemotionToken   string
	VerifyTLS        bool
	AIURL            string
	AIToken          string
	AIModel          string
	ExecutionTimeout int
	// RestartWait is the T3 setting restart_wait (seconds): how long a kernel
	// gets to restart after an interrupt; default DefaultRestartWait.
	RestartWait      int
	PromptWidth      int
	Hotkey           string
	AutoRun          string
	JupyterURL       string
	JupyterToken     string
	JupyterPassword  string
	JupyterFolder    string
	JupyterVerifyTLS bool
	Agent            string
	// AgentCommand is the program of a CLI agent (a name on the PATH or a full path).
	AgentCommand string
	// DeveloperMode: chemotion_api branches in the settings, and the agent reports bugs.
	DeveloperMode bool
	GithubToken   string
	// HistoryAccess: the agent may read the saved conversations when asked.
	HistoryAccess bool
	// ChemotionTools: "auto" (chemotion_api's MCP tools when the release has them) or "skill".
	ChemotionTools string
	// ChemotionExtendedTools: also the admin, optional-service and version-history tools.
	ChemotionExtendedTools bool
	// TrainingData: record the built-in agent's conversations as teaching data.
	TrainingData bool
	// MCPServers are the MCP servers the user added, disabled ones included.
	MCPServers []MCPServer
	// ExplorerTypes are the element types the Explorer shows; nil = its defaults.
	ExplorerTypes []string
}

// Jupyter reports whether JupyterLab is configured.
func (c Config) Jupyter() bool { return c.JupyterURL != "" }

// UsesToken reports whether the Chemotion login uses the API token.
func (c Config) UsesToken() bool { return c.ChemotionToken != "" }

// AgentOf is the chosen agent (unknown values: "api").
func AgentOf(data *Map) string {
	agent := strings.TrimSpace(pyStrOr(data.Value("agent")))
	if agent == "" {
		agent = "api"
	}
	for _, a := range Agents {
		if a == agent {
			return agent
		}
	}
	return "api"
}

// AIToken is the token of the built-in "api" agent.
func AIToken(data *Map) string { return AgentToken(data, "api") }

// AgentToken is the token of agent, else its TokenEnvs variable; "" for agents without one.
func AgentToken(data *Map, agent string) string {
	key := AgentKeysOf[agent].Token
	if key == "" {
		return ""
	}
	if t := strings.TrimSpace(data.Str(key)); t != "" {
		return t
	}
	if env := TokenEnvs[agent]; env != "" {
		return strings.TrimSpace(os.Getenv(env))
	}
	return ""
}

// ModelName is how menus show a model; "" is a CLI agent's own default.
func ModelName(model string) string {
	if model == "" {
		return "default model"
	}
	return model
}

func isCLI(agent string) bool {
	for _, a := range CLIAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// AIProblem is why data cannot be used to talk to the AI model, or "".
func AIProblem(data *Map) string {
	agent := AgentOf(data)
	trim := func(key string) string { return strings.TrimSpace(data.Str(key)) }
	if isCLI(agent) {
		if trim(AgentKeysOf[agent].Command) == "" {
			return fmt.Sprintf("Set the %s command in the settings.", AgentLabels[agent])
		}
		return ""
	}
	if agent == "ollama" {
		if trim("ollama_url") == "" {
			return "Set the Ollama URL in the settings."
		}
		if trim("ollama_model") == "" {
			return "Choose an Ollama model in the settings."
		}
		return ""
	}
	if agent == "gemini" {
		if trim("gemini_url") == "" {
			return "Set the Gemini API URL in the settings."
		}
		if AgentToken(data, agent) == "" {
			return fmt.Sprintf("Set the Gemini API key in the settings (or %s).", GeminiTokenEnv)
		}
		if trim("gemini_model") == "" {
			return "Choose a Gemini model in the settings."
		}
		return ""
	}
	if trim("ai_url") == "" {
		return "Set the AI URL in the settings."
	}
	if trim("ai_model") == "" {
		return "Set the AI model in the settings."
	}
	if AIToken(data) == "" && strings.TrimRight(trim("ai_url"), "/") == KIToolboxURL {
		return fmt.Sprintf("Set the KI-Toolbox token in the settings (or %s).", AITokenEnv)
	}
	return ""
}

// JupyterProblem is why the JupyterLab settings cannot be used, or "" (also when it is off).
func JupyterProblem(data *Map) string {
	if strings.TrimSpace(data.Str("jupyter_url")) == "" {
		return ""
	}
	if strings.TrimSpace(data.Str("jupyter_token")) == "" && data.Str("jupyter_password") == "" {
		return "Set the JupyterLab token or password in the settings."
	}
	return ""
}

// JupyterFolder is the folder below the Jupyter root, without leading/trailing slashes.
func JupyterFolder(data *Map) string {
	if f := strings.Trim(strings.TrimSpace(data.Str("jupyter_folder")), "/\\"); f != "" {
		return f
	}
	return DefaultJupyterFolder
}

// ExplorerTypes are the element types the Explorer shows (names, as the user
// chose them; names this server does not know are kept: another server may
// have them), or nil while nothing was chosen (the Explorer's defaults).
// A chosen empty list is a non-nil empty slice.
func ExplorerTypes(data *Map) []string {
	list, ok := data.Value("explorer_types").([]any)
	if !ok {
		return nil
	}
	chosen := []string{}
	for _, v := range list {
		name, ok := v.(string)
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		dup := false
		for _, c := range chosen {
			dup = dup || c == name
		}
		if !dup {
			chosen = append(chosen, name)
		}
	}
	return chosen
}

// ConfigProblem is why data cannot be used to talk to Chemotion, or "". With
// an API token the user and password are not needed (D2).
func ConfigProblem(data *Map) string {
	url := strings.TrimSpace(data.Str("url"))
	if url == "" || url == ExampleURL {
		return "Set the Chemotion URL in the settings."
	}
	if strings.TrimSpace(data.Str("chemotion_token")) != "" {
		return ""
	}
	if strings.TrimSpace(data.Str("user")) == "" {
		return "Set the Chemotion user in the settings."
	}
	if os.Getenv(PasswordEnv) == "" && data.Str("password") == "" {
		return "Set the Chemotion password in the settings (or CHEMOTION_PASSWORD)."
	}
	return ""
}

// pyInt is Python's int(v) for a JSON value; ok is false where it raises.
func pyInt(v any) (int, bool) {
	switch t := v.(type) {
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		return floatToInt(t)
	case json.Number:
		if i, err := strconv.ParseInt(string(t), 10, 64); err == nil {
			return int(i), true
		}
		if f, err := strconv.ParseFloat(string(t), 64); err == nil {
			return floatToInt(f)
		}
	case string:
		s := strings.ReplaceAll(strings.TrimSpace(t), "_", "") // Python allows 1_0
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func floatToInt(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e15 {
		return 0, false
	}
	return int(f), true // truncates toward zero, like int()
}

// LoadConfig is the validated config. It returns a *ValueError while the
// config is incomplete.
func LoadConfig(opt Options) (Config, error) {
	data := ReadRawConfig(Options{Retry: opt.Retry, MainThread: opt.MainThread, NoSecrets: opt.NoSecrets})
	if data.KeyringProblem != "" && !opt.KeyringOptional {
		// Not "set the password": it is stored, only not readable now.
		return Config{}, &ValueError{fmt.Sprintf("Could not read the passwords and tokens from the system keyring: %s.", data.KeyringProblem)}
	}
	if problem := ConfigProblem(data.Map); problem != "" {
		return Config{}, &ValueError{fmt.Sprintf("%s (%s)", problem, paths.ConfigFile())}
	}
	return buildConfig(data.Map, false), nil
}

// ConfigFromMap is the validated config of a settings Map that did not come from config.json (the
// headless program's config object; the caller merges it over Example() first). Nothing is read from
// or written to disk or the keyring. It returns a *ValueError while the config is incomplete. A
// password given in the Map wins over CHEMOTION_PASSWORD (which only fills an empty one): the
// caller's config may name another ELN than the saved one the variable is for.
func ConfigFromMap(data *Map) (Config, error) {
	if problem := ConfigProblem(data); problem != "" {
		return Config{}, &ValueError{problem}
	}
	return buildConfig(data, true), nil
}

// buildConfig turns a complete settings Map into a Config. givenPassword: the Map's password wins
// over CHEMOTION_PASSWORD (else the variable overrides it, as config.py's load_config does).
func buildConfig(data *Map, givenPassword bool) Config {
	timeout, width := DefaultExecutionTimeout, DefaultPromptWidth
	t, ok1 := pyInt(orDefault(data, "execution_timeout", DefaultExecutionTimeout))
	w, ok2 := pyInt(orDefault(data, "prompt_width", DefaultPromptWidth))
	if ok1 && ok2 {
		timeout, width = t, w
	}
	restart := DefaultRestartWait
	if r, ok := pyInt(orDefault(data, "restart_wait", DefaultRestartWait)); ok {
		restart = max(1, r)
	}
	autoRun := strings.TrimSpace(pyStrOr(data.Value("auto_run")))
	if autoRun == "" {
		autoRun = "off"
	}
	valid := false
	for _, m := range AutoRunModes {
		valid = valid || m == autoRun
	}
	if !valid {
		autoRun = "off"
	}
	agent := AgentOf(data)
	keys := AgentKeysOf[agent]
	trim := func(key string) string { return strings.TrimSpace(data.Str(key)) }
	password := os.Getenv(PasswordEnv)
	if password == "" || (givenPassword && data.Str("password") != "") {
		password = data.Str("password")
	}
	cfg := Config{
		URL:                    strings.TrimRight(trim("url"), "/"),
		User:                   trim("user"),
		Password:               password,
		ChemotionToken:         trim("chemotion_token"),
		VerifyTLS:              data.BoolDefault("verify_tls", true),
		AIModel:                trim(keys.Model),
		ExecutionTimeout:       max(10, timeout),
		RestartWait:            restart,
		PromptWidth:            max(360, width),
		Hotkey:                 trim("hotkey"),
		AutoRun:                autoRun,
		JupyterToken:           trim("jupyter_token"),
		JupyterPassword:        data.Str("jupyter_password"),
		JupyterFolder:          JupyterFolder(data),
		JupyterVerifyTLS:       data.BoolDefault("jupyter_verify_tls", true),
		Agent:                  agent,
		DeveloperMode:          data.BoolDefault("developer_mode", false),
		GithubToken:            trim("github_token"),
		HistoryAccess:          data.BoolDefault("history_access", false),
		TrainingData:           data.BoolDefault("training_data", false),
		ChemotionTools:         ChemotionToolsOf(data),
		ChemotionExtendedTools: data.BoolDefault("chemotion_extended_tools", false),
		MCPServers:             MCPServers(data),
		ExplorerTypes:          ExplorerTypes(data),
	}
	if keys.URL != "" {
		cfg.AIURL = strings.TrimRight(trim(keys.URL), "/")
	}
	cfg.AIToken = AgentToken(data, agent)
	if keys.Command != "" {
		cfg.AgentCommand = trim(keys.Command)
	}
	// Incomplete JupyterLab settings switch it off (JupyterProblem says why).
	if JupyterProblem(data) == "" {
		cfg.JupyterURL = strings.TrimRight(trim("jupyter_url"), "/")
	}
	return cfg
}

// orDefault is data.get(key, default): the default only for a missing key.
func orDefault(data *Map, key string, def any) any {
	if v, ok := data.Get(key); ok {
		return v
	}
	return def
}

// ChemotionToolsOf is the chemotion_tools setting: "skill", else "auto".
func ChemotionToolsOf(data *Map) string {
	if strings.TrimSpace(data.Str("chemotion_tools")) == "skill" {
		return "skill"
	}
	return "auto"
}
