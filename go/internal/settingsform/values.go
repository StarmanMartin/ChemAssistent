package settingsform

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
)

// AgentField names the fields of an agent's rows (config.AgentKeysOf).
type AgentField string

const (
	FieldURL     AgentField = "url"
	FieldToken   AgentField = "token"
	FieldCommand AgentField = "command"
	FieldModel   AgentField = "model"
)

// KeyOf is the config key of an agent's field ("" when the agent has none).
func KeyOf(agent string, f AgentField) string {
	k := config.AgentKeysOf[agent]
	switch f {
	case FieldURL:
		return k.URL
	case FieldToken:
		return k.Token
	case FieldCommand:
		return k.Command
	case FieldModel:
		return k.Model
	}
	return ""
}

// HasField says whether the agent shows the row (the model row every agent has).
func HasField(agent string, f AgentField) bool { return KeyOf(agent, f) != "" }

// AgentFields are the visible fields' values of the chosen agent.
type AgentFields struct{ URL, Token, Command, Model string }

// Values is everything the form holds, as plain data.
type Values struct {
	URL, User, Password, ChemotionToken string
	VerifyTLS                           bool
	Hotkey                              string
	JupyterURL, JupyterToken            string
	JupyterPassword, JupyterFolder      string
	JupyterVerifyTLS                    bool
	DeveloperMode                       bool
	GithubToken                         string
	HistoryAccess, TrainingData         bool
	ChemotionExtendedTools              bool
	UseKeyring                          bool
	// Agent is the chosen agent; AgentValues keeps every agent's url/token/model/command by config key.
	Agent       string
	AgentValues map[string]string
	AutoRun     string
	// Numbers by NumberFields key.
	Numbers map[string]int
	MCP     []config.MCPServer
}

// AgentKeyList is every config key of every agent.
func AgentKeyList() []string {
	var keys []string
	for _, agent := range config.Agents {
		k := config.AgentKeysOf[agent]
		for _, key := range []string{k.URL, k.Token, k.Command, k.Model} {
			if key != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// FromData reads the form's initial values from the raw config.
func FromData(data *config.Map) *Values {
	v := &Values{
		URL: data.Str("url"), User: data.Str("user"), Password: data.Str("password"),
		ChemotionToken: data.Str("chemotion_token"), VerifyTLS: data.BoolDefault("verify_tls", true),
		Hotkey: data.Str("hotkey"), JupyterURL: data.Str("jupyter_url"), JupyterToken: data.Str("jupyter_token"),
		JupyterPassword: data.Str("jupyter_password"), JupyterFolder: data.Str("jupyter_folder"),
		JupyterVerifyTLS: data.BoolDefault("jupyter_verify_tls", true), DeveloperMode: data.BoolDefault("developer_mode", false),
		GithubToken: data.Str("github_token"), HistoryAccess: data.BoolDefault("history_access", false),
		TrainingData: data.BoolDefault("training_data", false), ChemotionExtendedTools: data.BoolDefault("chemotion_extended_tools", false), UseKeyring: config.UsesKeyring(data),
		Agent: config.AgentOf(data), AgentValues: map[string]string{}, Numbers: map[string]int{},
		MCP: config.MCPServers(data),
	}
	for _, key := range AgentKeyList() {
		v.AgentValues[key] = data.Str(key)
	}
	for _, f := range NumberFields {
		v.Numbers[f.Key] = IntValue(data, f.Key, f.Lower, f.Upper)
	}
	v.AutoRun = strings.TrimSpace(data.Str("auto_run"))
	if !contains(config.AutoRunModes, v.AutoRun) {
		v.AutoRun = "off"
	}
	return v
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// IntValue is _int_value: max(lower, int(data[key])), the default of config.Example when it is no number.
func IntValue(data *config.Map, key string, lower, upper int) int {
	n, ok := toInt(data.Value(key))
	if !ok {
		n, _ = toInt(config.Example().Value(key))
	}
	return min(max(lower, n), upper)
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case json.Number: // what config.Map holds for every number read from config.json
		if n, err := t.Int64(); err == nil {
			return int(n), true
		}
		f, err := t.Float64()
		if err != nil {
			return 0, false
		}
		return toInt(f)
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return 0, false
		}
		return int(t), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	}
	return 0, false
}

// Fields are the chosen agent's values (what the visible rows show).
func (v *Values) Fields() AgentFields {
	get := func(f AgentField) string { return v.AgentValues[KeyOf(v.Agent, f)] }
	return AgentFields{URL: get(FieldURL), Token: get(FieldToken), Command: get(FieldCommand), Model: get(FieldModel)}
}

// StoreFields keeps the visible rows' values under the chosen agent's keys (_store_agent_fields).
func (v *Values) StoreFields(f AgentFields) {
	set := func(field AgentField, value string) {
		if key := KeyOf(v.Agent, field); key != "" {
			v.AgentValues[key] = value
		}
	}
	set(FieldURL, strings.TrimRight(strings.TrimSpace(f.URL), "/"))
	set(FieldToken, strings.TrimSpace(f.Token))
	set(FieldCommand, strings.TrimSpace(f.Command))
	set(FieldModel, strings.TrimSpace(f.Model))
}

// SwitchAgent stores the visible fields under the old agent and chooses another; the new agent's values
// come back through Fields.
func (v *Values) SwitchAgent(visible AgentFields, agent string) {
	v.StoreFields(visible)
	v.Agent = agent
}

// Normalize is what _form_values does after reading the widgets: trimmed texts, a token split off the
// JupyterLab URL, the folder's default, numbers within their bounds.
func (v *Values) Normalize() {
	v.URL = strings.TrimRight(strings.TrimSpace(v.URL), "/")
	v.User = strings.TrimSpace(v.User)
	v.ChemotionToken = strings.TrimSpace(v.ChemotionToken)
	v.Hotkey = strings.TrimSpace(v.Hotkey)
	v.JupyterURL = strings.TrimSpace(v.JupyterURL)
	v.JupyterToken = strings.TrimSpace(v.JupyterToken)
	v.JupyterFolder = strings.TrimSpace(v.JupyterFolder)
	v.GithubToken = strings.TrimSpace(v.GithubToken)
	if v.JupyterURL != "" {
		// A URL as Jupyter prints it carries the token: keep them apart.
		base, urlToken := jupyter.SplitURL(v.JupyterURL)
		v.JupyterURL = base
		if v.JupyterToken == "" {
			v.JupyterToken = urlToken
		}
	}
	v.JupyterFolder = config.JupyterFolder(config.MapOf("jupyter_folder", v.JupyterFolder))
	for _, f := range NumberFields {
		v.Numbers[f.Key] = min(max(f.Lower, v.Numbers[f.Key]), f.Upper)
	}
	if !contains(config.AutoRunModes, v.AutoRun) {
		v.AutoRun = "off"
	}
}

// Apply puts the values into data (keys unknown to the form stay), like `self.data.update(values)`.
func (v *Values) Apply(data *config.Map) {
	data.Set("url", v.URL)
	data.Set("user", v.User)
	data.Set("password", v.Password)
	data.Set("chemotion_token", v.ChemotionToken)
	data.Set("verify_tls", v.VerifyTLS)
	data.Set("hotkey", v.Hotkey)
	data.Set("jupyter_url", v.JupyterURL)
	data.Set("jupyter_token", v.JupyterToken)
	data.Set("jupyter_password", v.JupyterPassword)
	data.Set("jupyter_folder", v.JupyterFolder)
	data.Set("jupyter_verify_tls", v.JupyterVerifyTLS)
	data.Set("developer_mode", v.DeveloperMode)
	data.Set("github_token", v.GithubToken)
	data.Set("history_access", v.HistoryAccess)
	data.Set("training_data", v.TrainingData)
	data.Set("chemotion_extended_tools", v.ChemotionExtendedTools)
	data.Set("use_keyring", v.UseKeyring)
	list := make([]any, 0, len(v.MCP))
	for _, s := range v.MCP {
		list = append(list, s.Entry())
	}
	data.Set("mcp_servers", list)
	for key, value := range v.AgentValues {
		data.Set(key, value)
	}
	data.Set("agent", v.Agent)
	for key, n := range v.Numbers {
		data.Set(key, n)
	}
	data.Set("auto_run", v.AutoRun)
}

// Merged is a copy of base (the config as read) with the values applied: what Save writes.
func (v *Values) Merged(base *config.Map) *config.Map {
	data := base.Clone()
	v.Apply(data)
	return data
}

// Secrets points at every secret field by config key: the form's own and the agents' tokens. It must
// cover config.SecretKeys exactly (asserted by the tests: a secret missing here would be deleted by a
// save that follows a failed keyring read).
func (v *Values) Secrets() map[string]*string {
	m := map[string]*string{
		"password": &v.Password, "chemotion_token": &v.ChemotionToken,
		"jupyter_token": &v.JupyterToken, "jupyter_password": &v.JupyterPassword, "github_token": &v.GithubToken,
	}
	for _, agent := range config.Agents {
		if key := config.AgentKeysOf[agent].Token; key != "" {
			value := v.AgentValues[key]
			p := new(string)
			*p = value
			m[key] = p
		}
	}
	return m
}

// RedactValues are the secrets as the form holds them (they must not appear in a training export).
func (v *Values) RedactValues() []string {
	var out []string
	for _, key := range config.SecretKeys {
		if p := v.Secrets()[key]; p != nil && *p != "" {
			out = append(out, *p)
		}
	}
	return out
}

// RecoverSecrets is _recover_secrets after the keyring was read again: it fills the secret fields that
// are still empty. problem is non-empty (and nothing is filled) when the keyring cannot be read again;
// then a save would delete the secrets and must not happen.
func (v *Values) RecoverSecrets(raw *config.RawConfig) (problem string) {
	if raw.KeyringProblem != "" {
		return "Not saved: the passwords and tokens in the system keyring cannot be read (" + raw.KeyringProblem + "), and saving would delete them."
	}
	fill := func(p *string, key string) {
		if *p == "" {
			*p = raw.Str(key)
		}
	}
	fill(&v.Password, "password")
	fill(&v.ChemotionToken, "chemotion_token")
	fill(&v.JupyterToken, "jupyter_token")
	fill(&v.JupyterPassword, "jupyter_password")
	fill(&v.GithubToken, "github_token")
	for _, agent := range config.Agents {
		if key := config.AgentKeysOf[agent].Token; key != "" && v.AgentValues[key] == "" {
			v.AgentValues[key] = raw.Str(key)
		}
	}
	return ""
}

// KeyringReadText is the status line while the keyring could not be read when the window opened.
func KeyringReadText(problem string) string {
	return "Could not read the passwords and tokens from the system keyring (" + problem + "). Unlock it: Save reads it again first."
}
