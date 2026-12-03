package setupai

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

func setup(t *testing.T) *keystoretest.Fake {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	return keystoretest.Install(t)
}

func writeConfig(t *testing.T, text string) {
	t.Helper()
	if err := config.EnsureExampleConfig(); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if err := os.WriteFile(paths.ConfigFile(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		config.ResetForTest()
	}
}

func run(t *testing.T, env map[string]string, tty bool, answer string) string {
	t.Helper()
	var out bytes.Buffer
	asked := 0
	Run(Options{
		Out:         &out,
		Getenv:      func(k string) string { return env[k] },
		Interactive: &tty,
		Ask: func(string) (string, error) {
			asked++
			if answer == "!" {
				return "", errors.New("eof")
			}
			return answer, nil
		},
	})
	if !tty && asked > 0 {
		t.Fatal("asked without a terminal")
	}
	return out.String()
}

func TestTokenFromEnvironmentGoesIntoTheKeyring(t *testing.T) {
	fake := setup(t)
	writeConfig(t, "")
	out := run(t, map[string]string{config.AITokenEnv: " tok-1 "}, false, "")
	// The storage note names the platform's keyring ("Windows Credential Manager" there); the secret
	// itself goes into the test's fake keyring on every platform (checked below).
	keyringName := "system keyring"
	if runtime.GOOS == "windows" {
		keyringName = "Windows Credential Manager"
	}
	if !strings.Contains(out, "Took the AI token from KI_TOOLBOX_API_KEY.") || !strings.Contains(out, "saved in: "+keyringName) {
		t.Fatalf("output: %q", out)
	}
	if fake.Secrets()["ai_token"] != "tok-1" {
		t.Fatalf("keyring: %v", fake.Secrets())
	}
	text, _ := os.ReadFile(paths.ConfigFile())
	if strings.Contains(string(text), "tok-1") || !strings.Contains(string(text), `"secret_store": "keyring"`) {
		t.Fatalf("config.json: %s", text)
	}
}

func TestAsksOnATerminalOnlyForTheKIToolbox(t *testing.T) {
	setup(t)
	writeConfig(t, "")
	out := run(t, nil, true, " the-key ")
	if strings.Contains(out, "no AI token") {
		t.Fatalf("output: %q", out)
	}
	if got := config.ReadRawConfig(config.Options{}).Str("ai_token"); got != "the-key" {
		t.Fatalf("token %q", got)
	}
	// Another endpoint: no question.
	writeConfig(t, `{"ai_url": "http://localhost:1/v1"}`)
	if out := run(t, nil, true, "x"); !strings.Contains(out, "Warning: no AI token set.") {
		t.Fatalf("output: %q", out)
	}
}

func TestNoTokenWarnsAndEmptyAnswerSkips(t *testing.T) {
	setup(t)
	writeConfig(t, "")
	if out := run(t, nil, false, ""); !strings.Contains(out, "Warning: no AI token set. Enter it in ChemAssistent Settings (API token).") {
		t.Fatalf("output: %q", out)
	}
	if out := run(t, nil, true, "  "); !strings.Contains(out, "Warning: no AI token set.") {
		t.Fatalf("output: %q", out)
	}
	if out := run(t, nil, true, "!"); !strings.Contains(out, "Warning: no AI token set.") {
		t.Fatalf("output: %q", out)
	}
}

func TestTokenAlreadySetAndDefaultsFilled(t *testing.T) {
	fake := setup(t)
	writeConfig(t, `{"ai_token": "have", "ai_model": "ki-toolbox/complex-local", "gemini_model": "x"}`)
	out := run(t, map[string]string{config.AITokenEnv: "other"}, true, "x")
	if !strings.Contains(out, "AI token already set.") {
		t.Fatalf("output: %q", out)
	}
	data := config.ReadRawConfig(config.Options{})
	if data.Str("ai_model") != "alias.complex-local" || data.Str("ai_token") != "have" || fake.Secrets()["ai_token"] != "have" {
		t.Fatalf("model %q token %q keyring %v", data.Str("ai_model"), data.Str("ai_token"), fake.Secrets())
	}
	if data.Str("ai_url") != config.KIToolboxURL { // a missing key gets its default
		t.Fatalf("ai_url %q", data.Str("ai_url"))
	}
}

func TestOtherAgents(t *testing.T) {
	setup(t)
	writeConfig(t, `{"agent": "claude"}`)
	if out := run(t, nil, false, ""); !strings.Contains(out, "Agent: Claude Code CLI; no API token needed.") {
		t.Fatalf("output: %q", out)
	}
	writeConfig(t, `{"agent": "gemini"}`)
	if out := run(t, nil, false, ""); !strings.Contains(out, "Warning: Agent Built-in agent · Google Gemini API has no API key.") {
		t.Fatalf("output: %q", out)
	}
	t.Setenv(config.GeminiTokenEnv, "g")
	if out := run(t, nil, false, ""); strings.Contains(out, "Warning") {
		t.Fatalf("output: %q", out)
	}
}

func TestKeyringProblemSavesNothing(t *testing.T) {
	fake := setup(t)
	writeConfig(t, `{"secret_store": "keyring", "ai_model": "mine"}`)
	config.ResetForTest()
	fake.SetFail(true)
	before, _ := os.ReadFile(paths.ConfigFile())
	out := run(t, map[string]string{config.AITokenEnv: "tok"}, false, "")
	after, _ := os.ReadFile(paths.ConfigFile())
	if !strings.Contains(out, "could not read the system keyring") || string(before) != string(after) {
		t.Fatalf("output %q, config changed: %v", out, string(before) != string(after))
	}
}
