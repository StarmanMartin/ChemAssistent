// Package settingsform is the GTK-free logic of the settings window (port of settings.py): the form's
// values and their conversion to and from config keys, validation, which rows an agent shows, the
// recovery of secrets after a failed keyring read, the Chemotion version row, MCP server editing and
// installing a chemotion_api release on the Jupyter server. The window itself is in package ui.
package settingsform

import (
	"fmt"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// AgentURLs is the URL offered in the agents' URL field.
var AgentURLs = map[string]string{"api": config.KIToolboxURL, "gemini": config.GeminiURL, "ollama": config.OllamaURL}

// AgentNotes is what the settings say below the agent's fields.
var AgentNotes = map[string]string{
	"api": fmt.Sprintf("Any OpenAI-compatible API. KIT KI-Toolbox: create an API key at %s.",
		strings.SplitN(config.KIToolboxURL, "/api", 2)[0]),
	"gemini": "Google's Gemini API. Create an API key at https://aistudio.google.com/apikey; " +
		"“Load models” lists the models it may use.",
	"ollama": "A local Ollama (ollama serve); “Load models” lists the models you pulled. " +
		"Pick one that supports tool calls.",
	"claude": "Uses your Claude Code login (run claude once in a terminal to sign in). Its own tools " +
		"are switched off: like the built-in agent it reads the workspace and the attachments, " +
		"and its code runs only through the result panel. Empty model: Claude Code's default.",
	"codex": "Uses your Codex login (codex login). Its shell and web tools are switched off: like the " +
		"built-in agent it reads the workspace and the attachments, and its code runs only " +
		"through the result panel. Empty model: Codex's default.",
}

// CLINotAvailable is added to the notes of the CLI agents: the Go app has no CLI agents yet (G6), the
// same text the app gives when one is chosen.
const CLINotAvailable = "The command-line agents (Claude Code, Codex) are not available in this version yet."

// AgentWarnings are shown (and kept, unlike AgentNotes) while the agent is chosen; Pango markup.
var AgentWarnings = map[string]string{
	"gemini": "<b>⚠ Gemini API keys can be free of charge (without billing).</b> According to " +
		"<a href=\"https://ai.google.dev/gemini-api/terms\">Google's terms</a>, Google may use " +
		"what you send to the free Gemini API, and the answers, to improve and train its models, " +
		"and human reviewers may read them: that includes the ELN data the assistant reads. " +
		"Do not use a free key for confidential or unpublished data. (The terms make an exception " +
		"for the EEA, Switzerland and the UK, where the paid-service data terms apply to the free " +
		"tier too.)",
}

// NumberField is a spin button of the form: key, label, bounds (the same lower bounds LoadConfig clamps to).
type NumberField struct {
	Key, Label string
	Lower      int
	Upper      int
}

// NumberFields are execution_timeout and prompt_width (restart_wait is T3's addition).
var NumberFields = []NumberField{
	{"execution_timeout", "Max. run time per snippet (seconds)", 10, 86400},
	{"restart_wait", "Wait for a kernel restart after an interrupt (seconds)", 1, 600},
	{"prompt_width", "Prompt width", 360, 4000},
}

// Texts of the notes under the fields (settings.py).
const (
	TokenNote = "Create one in Chemotion under Account & Profile → Account → Authentication Token " +
		"(the ELN asks for two-factor authentication first). With a token, user and " +
		"password are only used when the token is refused."
	PasswordEnvNote = "CHEMOTION_PASSWORD is set in the environment and overrides this password."
	JupyterIntro    = "Optional: analyses (RDKit, pandas, plots, ...) in your JupyterLab."
	JupyterNote     = "Each conversation gets a folder with a notebook there; files the assistant " +
		"exchanges between Chemotion and Jupyter go through it."
	AIIntro       = "The built-in agent against an OpenAI-compatible API, Google Gemini or Ollama, or a CLI agent."
	MCPIntro      = "Tools from other programs for the assistant (Model Context Protocol): files, databases, web search, other services. Every tool call shows up in the result panel like code. You can also let the assistant add a server: start a message with /mcp, e.g. “/mcp add a server for the files in my Documents folder”."
	HotkeyNote    = "Press it twice quickly to open the prompt from anywhere. While it is set, a single press no longer reaches other programs (e.g. completion in editors). Empty turns it off."
	HotkeyWindows = " Applies after restarting the app."
	AutoRunNote   = "Auto-run starts a snippet without your confirmation; you can still stop it while it runs. “Read-only code” still asks for anything that creates, changes or deletes data, or writes files. New conversations start with this mode; the menu in a conversation's header can change it while it is open."
	RestartNote   = "After a snippet is interrupted (time limit or Stop), its JupyterLab kernel gets this long to answer again before it is restarted."
	LessonsIntro  = "What the assistant learned about its tools (chemotion_api, packages, JupyterLab): every conversation gets these notes. The assistant adds them after it fixed a failing snippet; edit or delete what is wrong."
	TrainingInfo  = "Stores whole conversations of the built-in agent (not the CLI agents) for training smaller models: including ELN data the assistant saw, the code, your Run, Edit and Reject decisions and your ratings. It stays on this computer in %s until you export it. The export removes the Chemotion URL, your login and local paths, but not the ELN data itself (names, structures, values): check it before sharing."
	HistoryTip    = "On: when you ask about earlier conversations, the assistant may search and read the saved ones (all of them, also those held with another model); what it reads goes to the AI model. It never reads them on its own."
	KeyringTip    = "Off: all passwords and tokens are saved in plain text in %s (readable only by you), and removed from the keyring."
	MCPNote       = "Changes apply to the next conversation after Save. Values of environment variables and headers (e.g. API keys) are saved in %s (readable only by you), not in the keyring. Commands like npx or uvx download the server on its first start."
	MCPTestTip    = "Testing a server starts it: this comes with the MCP support of a later version."
	InstallTip    = "Install the chemotionapi release for this Chemotion version on your JupyterLab server (in developer mode: any release) and rebuild the API reference for the assistant. Applies to the next snippet and the next conversation."
	ServiceTip    = "Stops or starts the installed top-bar app. A copy started by hand is not affected."
	ServiceStub   = "Not available in this version yet: the installed app comes with the installers."
)

// DetectDelayMS: the URL field paused this long, then the server's ELN version is read.
const DetectDelayMS = 800

// DeveloperNote is the note of the Developer tab.
func DeveloperNote(repo string) string {
	return "The assistant reports every bug it finds in chemotion_api as an issue of " + repo +
		" on GitHub, with the date, the AI model, the Chemotion instance (URL, version) and the " +
		"chemotion_api release. The Chemotion tab also offers every release of chemotion_api. " +
		"Applies to the next conversation."
}

// GithubTokenTip and ClassicTokenTip are the tooltips of the token buttons.
func GithubTokenTip(repo string) string {
	return "Opens GitHub's form for a fine-grained token, filled in with only “Issues: read and write”. " +
		"Choose “Only select repositories” → " + strings.SplitN(repo, "/", 2)[1] + " there."
}

func ClassicTokenTip(repo string) string {
	return "For non-members of " + strings.SplitN(repo, "/", 2)[0] + ": GitHub's form for a classic token with public_repo " +
		"(fine-grained tokens cannot write to public repositories of other organizations)."
}

// GithubTokenNote is the long note under the token buttons.
func GithubTokenNote(repo, issuesDir string) string {
	org := strings.SplitN(repo, "/", 2)[0]
	return "A fine-grained token with “Issues: read and write” on the repository: the button fills " +
		"in everything but the repository (choose “Only select repositories” → " + repo + "); " +
		"it works if you are a member of " + org + ". Otherwise a classic token " +
		"with public_repo. Without a token, every report is saved in " + issuesDir + " and the " +
		"assistant gives you a link to GitHub's new-issue form, filled in, to submit it yourself."
}
