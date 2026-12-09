package config

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

func TestAIProblems(t *testing.T) {
	setup(t)
	base := MapOf("ai_url", "https://some.box/api/v1", "ai_model", "m")
	if p := AIProblem(base); p != "" {
		t.Fatal(p)
	}
	// The KI-Toolbox needs a token (or its environment variable).
	ki := MapOf("ai_url", KIToolboxURL, "ai_model", "m")
	contains(t, AIProblem(ki), "KI-Toolbox token")
	if p := AIProblem(with(ki, "ai_token", "t")); p != "" {
		t.Fatal(p)
	}
	contains(t, AIProblem(with(ki, "ai_url", " ")), "AI URL")
	contains(t, AIProblem(with(ki, "ai_model", "")), "AI model")
}

func TestGeminiProblems(t *testing.T) {
	setup(t)
	gemini := MapOf("agent", "gemini", "gemini_url", GeminiURL, "gemini_model", "gemini-flash")
	contains(t, AIProblem(gemini), "Gemini API key")
	// Not the KI-Toolbox token: each agent has its own.
	contains(t, AIProblem(with(gemini, "ai_token", "t")), "Gemini API key")
	if p := AIProblem(with(gemini, "gemini_token", "g")); p != "" {
		t.Fatal(p)
	}
	contains(t, AIProblem(with(gemini, "gemini_token", "g", "gemini_model", "")), "Gemini model")
	t.Setenv("GEMINI_API_KEY", "from the environment")
	if p := AIProblem(gemini); p != "" {
		t.Fatal(p)
	}
}

func TestOtherAgentsProblems(t *testing.T) {
	setup(t)
	contains(t, AIProblem(MapOf("agent", "claude", "claude_command", " ")), "Claude Code CLI command")
	if p := AIProblem(MapOf("agent", "codex", "codex_command", "codex")); p != "" {
		t.Fatal(p)
	}
	contains(t, AIProblem(MapOf("agent", "ollama", "ollama_url", "")), "Ollama URL")
	contains(t, AIProblem(MapOf("agent", "ollama", "ollama_url", OllamaURL)), "Ollama model")
	if AgentOf(MapOf("agent", "bogus")) != "api" || AgentOf(MapOf("agent", " Claude ")) != "api" || AgentOf(MapOf("agent", " claude ")) != "claude" {
		t.Fatal("AgentOf")
	}
	eq(t, ModelName(""), "default model", "model name")
}

func TestConfigProblems(t *testing.T) {
	setup(t)
	base := MapOf("url", "https://chemotion.real.example", "user", "u", "password", "p")
	if p := ConfigProblem(base); p != "" {
		t.Fatal(p)
	}
	contains(t, ConfigProblem(with(base, "url", ExampleURL)), "Chemotion URL")
	contains(t, ConfigProblem(with(base, "user", "")), "user")
	contains(t, ConfigProblem(with(base, "password", "")), "password")
	// CHEMOTION_PASSWORD wins over the file.
	t.Setenv(PasswordEnv, "from the environment")
	if p := ConfigProblem(with(base, "password", "")); p != "" {
		t.Fatal(p)
	}
}

func TestAnApiTokenNeedsNoUserAndPassword(t *testing.T) {
	setup(t)
	base := MapOf("url", "https://chemotion.real.example", "user", "", "password", "")
	contains(t, ConfigProblem(base), "user")
	if p := ConfigProblem(with(base, "chemotion_token", " tok ")); p != "" {
		t.Fatal(p)
	}
	contains(t, ConfigProblem(with(base, "chemotion_token", "tok", "url", "")), "Chemotion URL")
	// Token first, user and password as the fallback: both reach the Config.
	saveCfg(t, with(settings(), "chemotion_token", " tok "))
	c := load(t)
	if c.ChemotionToken != "tok" || !c.UsesToken() || c.User != "u" || c.Password != "p" {
		t.Fatalf("%+v", c)
	}
	saveCfg(t, with(settings(), "user", "", "password", "", "chemotion_token", "tok"))
	c = load(t)
	if c.ChemotionToken != "tok" || c.User != "" || c.Password != "" {
		t.Fatalf("%+v", c)
	}
	saveCfg(t, with(settings(), "chemotion_token", ""))
	if c = load(t); c.UsesToken() {
		t.Fatal("no token expected")
	}
}

func TestJupyterProblemsAndFolder(t *testing.T) {
	if JupyterProblem(MapOf("jupyter_url", "")) != "" { // off, never a problem
		t.Fatal("off is no problem")
	}
	contains(t, JupyterProblem(MapOf("jupyter_url", "http://j.test", "jupyter_token", "")), "token or password")
	if JupyterProblem(MapOf("jupyter_url", "http://j.test", "jupyter_token", "t")) != "" {
		t.Fatal("token is enough")
	}
	if JupyterFolder(MapOf()) != DefaultJupyterFolder || JupyterFolder(MapOf("jupyter_folder", "/My Lab/")) != "My Lab" {
		t.Fatal("folder")
	}
}

func TestLoadConfigValidatesAndClamps(t *testing.T) {
	setup(t)
	saveCfg(t, MapOf("url", "http://chemotion.test", "user", "u", "password", "p",
		"ai_url", "http://ai.test/v1", "ai_model", "m", "ai_token", "t",
		"execution_timeout", 5, "prompt_width", 100, "auto_run", "bogus",
		"jupyter_url", "http://j.test", "jupyter_token", "t", "jupyter_folder", "/Lab/"))
	c := load(t)
	if c.URL != "http://chemotion.test" {
		t.Fatal(c.URL)
	}
	if c.ExecutionTimeout != 10 { // minimum
		t.Fatal(c.ExecutionTimeout)
	}
	if c.PromptWidth != 360 { // minimum
		t.Fatal(c.PromptWidth)
	}
	if c.AutoRun != "off" { // unknown values are off
		t.Fatal(c.AutoRun)
	}
	if c.JupyterURL != "http://j.test" || c.JupyterFolder != "Lab" || !c.Jupyter() {
		t.Fatalf("%+v", c)
	}
	if c.AIToken != "t" {
		t.Fatal(c.AIToken)
	}
	if c.TrainingData { // opt-in
		t.Fatal("training data must be opt-in")
	}
	if c.RestartWait != 15 {
		t.Fatal(c.RestartWait)
	}
}

func TestLoadConfigNumbersLikePython(t *testing.T) {
	setup(t)
	for _, tc := range []struct {
		timeout, width any
		wantT, wantW   int
	}{
		{"600", "800", 600, 800},
		{700.9, 900.2, 700, 900},
		{"abc", 800, 300, 640},  // one bad value: both default (Python's one try block)
		{nil, 800, 300, 640},    // int(None) raises
		{true, 900, 10, 900},    // int(True) = 1, clamped
		{"6_0", 1000, 60, 1000}, // Python's int("6_0")
	} {
		saveCfg(t, with(settings(), "execution_timeout", tc.timeout, "prompt_width", tc.width))
		c := load(t)
		if c.ExecutionTimeout != tc.wantT || c.PromptWidth != tc.wantW {
			t.Fatalf("%v/%v -> %d/%d", tc.timeout, tc.width, c.ExecutionTimeout, c.PromptWidth)
		}
	}
}

func TestRestartWaitSetting(t *testing.T) {
	setup(t)
	if c := (func() Config { saveCfg(t, settings()); return load(t) })(); c.RestartWait != DefaultRestartWait {
		t.Fatal(c.RestartWait)
	}
	for in, want := range map[any]int{30: 30, "45": 45, 0: 1, "x": 15, nil: 15} {
		saveCfg(t, with(settings(), "restart_wait", in))
		if c := load(t); c.RestartWait != want {
			t.Fatalf("restart_wait %v -> %d, want %d", in, c.RestartWait, want)
		}
	}
}

func TestLoadConfigTakesTheChosenAgentsValues(t *testing.T) {
	setup(t)
	s := with(settings(), "agent", "gemini", "gemini_model", "gemini-flash", "gemini_token", "g")
	saveCfg(t, s)
	c := load(t)
	if c.Agent != "gemini" || c.AIURL != GeminiURL || c.AIToken != "g" || c.AIModel != "gemini-flash" {
		t.Fatalf("%+v", c)
	}
	// Ollama has no token: not the KI-Toolbox's either.
	saveCfg(t, with(s, "agent", "ollama", "ollama_model", "llama"))
	c = load(t)
	if c.AIURL != OllamaURL || c.AIToken != "" || c.AIModel != "llama" {
		t.Fatalf("%+v", c)
	}
	saveCfg(t, with(s, "agent", "claude", "claude_model", "opus"))
	c = load(t)
	if c.AgentCommand != "claude" || c.AIModel != "opus" || c.AIURL != "" {
		t.Fatalf("%+v", c)
	}
}

func TestTokenFromTheEnvironment(t *testing.T) {
	setup(t)
	saveCfg(t, with(settings(), "ai_token", ""))
	if c := load(t); c.AIToken != "" {
		t.Fatal(c.AIToken)
	}
	t.Setenv(AITokenEnv, " from-env ")
	if c := load(t); c.AIToken != "from-env" {
		t.Fatal(c.AIToken)
	}
	if AgentToken(MapOf(), "ollama") != "" {
		t.Fatal("ollama has no token")
	}
}

func TestLoadConfigRaisesWhileIncomplete(t *testing.T) {
	setup(t)
	saveCfg(t, MapOf("url", "http://chemotion.test", "user", "u")) // no password
	_, err := LoadConfig(Options{})
	if _, ok := err.(*ValueError); !ok || !strings.Contains(err.Error(), "password") || !strings.Contains(err.Error(), paths.ConfigFile()) {
		t.Fatalf("%v", err)
	}
}

func TestLegacyModelsAreMapped(t *testing.T) {
	setup(t)
	writeConfig(t, MapOf("ai_model", "ki-toolbox/claude-opus-5"))
	eq(t, raw().Str("ai_model"), LegacyModels["claude-opus-5"], "mapped")
	writeConfig(t, MapOf("ai_model", "ki-toolbox/some-new-one"))
	eq(t, raw().Str("ai_model"), "some-new-one", "unknown ids lose only the prefix")
}

func TestSecretsGoIntoTheKeyring(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	disk := onDisk(t)
	if disk["secret_store"] != "keyring" {
		t.Fatal(disk["secret_store"])
	}
	for _, key := range SecretKeys {
		if disk[key] != "" {
			t.Fatalf("%s is on disk: %v", key, disk[key])
		}
	}
	if disk["user"] != "u" {
		t.Fatal(disk["user"])
	}
	eq(t, keyring.Secrets(), map[string]string{"password": "p", "ai_token": "t", "jupyter_password": "jp", "github_token": "gh"}, "keyring")

	if raw().Str("password") != "p" {
		t.Fatal("read back")
	}
	c := load(t)
	if c.Password != "p" || c.AIToken != "t" || c.JupyterPassword != "jp" || c.GithubToken != "gh" {
		t.Fatalf("%+v", c)
	}
	// The environment still overrides the keyring.
	t.Setenv(PasswordEnv, "from the environment")
	if load(t).Password != "from the environment" {
		t.Fatal("env override")
	}
	// An emptied secret is deleted from the keyring.
	r := raw()
	r.Set("jupyter_password", "")
	r.Set("jupyter_token", "jt")
	saveCfg(t, r.Map)
	eq(t, keyring.Secrets(), map[string]string{"password": "p", "ai_token": "t", "jupyter_token": "jt", "github_token": "gh"}, "keyring after")
}

func TestSecretsAreReadAgainWhenTheFileChanges(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	keyring.Set("password", "changed elsewhere")
	if raw().Str("password") != "p" { // cached: config.json is unchanged
		t.Fatal("cache")
	}
	// Another process (the settings) saved: config.json changed.
	writeConfig(t, with(readFile(), "user", "v"))
	if raw().Str("password") != "changed elsewhere" {
		t.Fatal("reread")
	}
}

func TestAFailingKeyringIsAskedAgainLater(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	dropCache()
	keyring.SetFail(true)
	data := raw()
	contains(t, data.KeyringProblem, "locked")
	if data.Str("password") != "" {
		t.Fatal("secrets must be empty")
	}
	keyring.SetFail(false)
	data = raw()
	contains(t, data.KeyringProblem, "locked") // not before SecretRetry
	if data.Str("password") != "" {
		t.Fatal("not yet")
	}
	data = ReadRawConfig(Options{Retry: true}) // the settings' Save: at once
	if data.Str("password") != "p" || data.KeyringProblem != "" {
		t.Fatalf("%q %q", data.Str("password"), data.KeyringProblem)
	}
	if keyring.Reads() != 2 {
		t.Fatal(keyring.Reads())
	}
	if ReadRawConfig(Options{Retry: true}).Str("password") != "p" || keyring.Reads() != 2 { // retry does not read again what was read fine
		t.Fatal("retry read again")
	}
}

func TestABugWhileReadingTheKeyringIsAProblemToo(t *testing.T) {
	// Unrecorded, it would read as "no secrets", and a save would delete them.
	keyring := setup(t)
	saveCfg(t, settings())
	dropCache()
	keyring.SetReadAllError(errString("a GI binding changed"))
	data := raw()
	if data.Str("password") != "" {
		t.Fatal("empty")
	}
	contains(t, data.KeyringProblem, "a GI binding changed")
	_, err := LoadConfig(Options{})
	if err == nil || !strings.Contains(err.Error(), "system keyring: a GI binding changed") {
		t.Fatal(err)
	}
	if MigrateSecrets() {
		t.Fatal("migration must not run")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestUseKeyringEditedByHand(t *testing.T) {
	if !UsesKeyring(MapOf()) || !UsesKeyring(MapOf("use_keyring", true)) || !UsesKeyring(MapOf("use_keyring", "yes")) {
		t.Fatal("should use")
	}
	for _, v := range []any{false, 0, "false", "False", "no", "off", "0"} {
		if UsesKeyring(MapOf("use_keyring", v)) {
			t.Fatalf("%v", v)
		}
	}
}

func TestSecretsStayInTheFileWithoutAKeyring(t *testing.T) {
	setup(t)
	nokeyring(t)
	saveCfg(t, with(settings(), "secret_store", "keyring"))
	disk := onDisk(t)
	if _, ok := disk["secret_store"]; ok || disk["password"] != "p" {
		t.Fatal(disk)
	}
	if load(t).AIToken != "t" {
		t.Fatal("token")
	}
	contains(t, StorageLocationFor(true), "no system keyring")
	if MigrateSecrets() {
		t.Fatal("no migration without a keyring")
	}
}

func TestSecretsStayInTheFileWhenTheKeyringFails(t *testing.T) {
	keyring := setup(t)
	keyring.SetFail(true)
	saveCfg(t, settings())
	disk := onDisk(t)
	if _, ok := disk["secret_store"]; ok || disk["password"] != "p" {
		t.Fatal(disk)
	}
	keyring.SetFail(false)
	keyring.Set("password", "stale") // not consulted without the marker
	if raw().Str("password") != "p" {
		t.Fatal("file wins")
	}
}

func TestPlainTextSecretsAreMigrated(t *testing.T) {
	keyring := setup(t)
	writeConfig(t, settings()) // an older install
	if !MigrateSecrets() {
		t.Fatal("should migrate")
	}
	disk := onDisk(t)
	if disk["secret_store"] != "keyring" || disk["password"] != "" {
		t.Fatal(disk)
	}
	if keyring.Secrets()["password"] != "p" || load(t).Password != "p" {
		t.Fatal("keyring")
	}
	if MigrateSecrets() { // nothing left to move
		t.Fatal("second migration")
	}
	// A value typed into config.json later wins over the keyring and is moved too.
	writeConfig(t, with(readFile(), "ai_token", "new"))
	if raw().Str("ai_token") != "new" || !MigrateSecrets() {
		t.Fatal("typed value")
	}
	if keyring.Secrets()["ai_token"] != "new" || keyring.Secrets()["password"] != "p" {
		t.Fatal(keyring.Secrets())
	}
}

func TestNoMigrationWhileTheKeyringCannotBeRead(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	writeConfig(t, with(readFile(), "ai_token", "new"))
	keyring.SetFail(true)
	if MigrateSecrets() { // would have deleted the password
		t.Fatal("migrated")
	}
	keyring.SetFail(false)
	if keyring.Secrets()["password"] != "p" {
		t.Fatal("password lost")
	}
}

func TestTheConfigFileIsPrivate(t *testing.T) {
	setup(t)
	path := paths.ConfigFile()
	must(t, WritePrivateJSON(path, MapOf("password", "secret")))
	info, err := os.Stat(path)
	must(t, err)
	if paths.Windows == false && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if onDisk(t)["password"] != "secret" {
		t.Fatal("content")
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Fatal("tmp file left")
	}
}

func TestExplorerTypes(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	if load(t).ExplorerTypes != nil {
		t.Fatal("default is nil")
	}
	got := ExplorerTypes(MapOf("explorer_types", []any{"sample", " wrk ", "sample", json_(3), ""}))
	eq(t, got, []string{"sample", "wrk"}, "types")
	if ExplorerTypes(MapOf("explorer_types", "sample")) != nil {
		t.Fatal("a string is no list")
	}

	must(t, SaveSetting("explorer_types", []string{"reaction", "wrk"}))
	c := load(t)
	eq(t, c.ExplorerTypes, []string{"reaction", "wrk"}, "saved")
	if c.Password != "p" || keyring.Secrets()["password"] != "p" {
		t.Fatal("secrets touched")
	}
	must(t, SaveSetting("explorer_types", []string{}))
	if c = load(t); c.ExplorerTypes == nil || len(c.ExplorerTypes) != 0 { // everything hidden is a choice too
		t.Fatalf("%#v", c.ExplorerTypes)
	}

	writeConfig(t, with(readFile(), "user", "v")) // no cached secrets
	keyring.SetFail(true)                         // the keyring is not needed: only the one key changes
	must(t, SaveSetting("explorer_types", []string{"sample"}))
	keyring.SetFail(false)
	if keyring.Secrets()["password"] != "p" {
		t.Fatal("keyring changed")
	}
	disk := onDisk(t)
	if disk["user"] != "v" || disk["password"] != "" || disk[SecretStoreKey] != KeyringMarker {
		t.Fatal(disk)
	}
	eq(t, disk["explorer_types"], []string{"sample"}, "on disk")
	if load(t).Password != "p" {
		t.Fatal("password")
	}
	for _, key := range []string{"password", "chemotion_token", "use_keyring", "secret_store"} {
		if _, ok := SaveSetting(key, "x").(*ValueError); !ok {
			t.Fatalf("%s must be refused", key)
		}
	}
}

func json_(n int) any { return jsonNumber(n) }

func TestSaveSettingKeepsTheCachedSecrets(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	if load(t).Password != "p" {
		t.Fatal("password")
	}
	var reads counter
	keyring.SetOnRead(reads.inc)
	for n := 0; n < 3; n++ {
		must(t, SaveSetting("dock_layout", MapOf("n", n)))
		if load(t).Password != "p" {
			t.Fatal("password")
		}
	}
	if reads.get() != 0 {
		t.Fatalf("%d reads", reads.get())
	}
}

func TestTheKeyringCanBeSwitchedOff(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	if keyring.Secrets()["password"] != "p" {
		t.Fatal("password")
	}
	saveCfg(t, with(raw().Map, "use_keyring", false))
	disk := onDisk(t)
	if _, ok := disk["secret_store"]; ok || disk["password"] != "p" || disk["ai_token"] != "t" {
		t.Fatal(disk)
	}
	if len(keyring.Secrets()) != 0 { // not left behind
		t.Fatal(keyring.Secrets())
	}
	if load(t).Password != "p" {
		t.Fatal("password")
	}
	contains(t, StorageLocationFor(UsesKeyring(readFile())), "switched off")
	if MigrateSecrets() { // plain text stays, as chosen
		t.Fatal("migrated")
	}
	saveCfg(t, with(raw().Map, "use_keyring", true))
	if keyring.Secrets()["password"] != "p" || onDisk(t)["password"] != "" {
		t.Fatal("back to the keyring")
	}
}

func TestTheMainThreadDoesNotWaitForALockedKeyring(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	dropCache()
	unlocked := make(chan struct{})
	keyring.SetOnRead(func() { <-unlocked }) // the keyring shows its unlock prompt
	LimitMainThreadWait(200 * time.Millisecond)

	started := time.Now()
	data := ReadRawConfig(Options{MainThread: true})
	if time.Since(started) > 2*time.Second {
		t.Fatal("waited too long")
	}
	contains(t, data.KeyringProblem, "not answered yet")
	if data.Str("password") != "" {
		t.Fatal("empty")
	}
	// LoadConfig says why instead of asking for a password that is stored.
	_, err := LoadConfig(Options{MainThread: true})
	if err == nil || !strings.Contains(err.Error(), "Could not read the passwords and tokens from the system keyring") {
		t.Fatal(err)
	}
	if keyring.Reads() != 1 { // still the one read, not a new one per call
		t.Fatal(keyring.Reads())
	}
	close(unlocked)
	waitReader(t)
	if load(t).Password != "p" || raw().KeyringProblem != "" {
		t.Fatal("after unlock")
	}
}

func TestTheLastSecretsServeOnWhileTheKeyringIsReadAgain(t *testing.T) {
	// A read after SecretTTL is only a refresh: until it answers, the UI thread
	// gets the secrets it had, not an error.
	keyring := setup(t)
	saveCfg(t, settings())
	keyring.Set("password", "changed in Seahorse")
	unlocked := make(chan struct{})
	keyring.SetOnRead(func() { <-unlocked })
	LimitMainThreadWait(200 * time.Millisecond)
	SecretTTL = 0

	data := ReadRawConfig(Options{MainThread: true}) // starts the refresh and waits 0.2 s for it
	if data.Str("password") != "p" || data.KeyringProblem != "" {
		t.Fatalf("%q %q", data.Str("password"), data.KeyringProblem)
	}
	c, err := LoadConfig(Options{MainThread: true}) // a read it did not start: no wait
	if err != nil || c.Password != "p" {
		t.Fatal(c.Password, err)
	}
	if keyring.Reads() != 1 {
		t.Fatal(keyring.Reads())
	}
	close(unlocked)
	waitReader(t)
	SecretTTL = 300 * time.Second
	if raw().Str("password") != "changed in Seahorse" {
		t.Fatal("refreshed")
	}

	// After another program's save the old secrets may be wrong: none until the read is done.
	unlocked2 := make(chan struct{})
	keyring.SetOnRead(func() { <-unlocked2 })
	time.Sleep(10 * time.Millisecond) // a new mtime
	writeConfig(t, with(readFile(), "user", "v"))
	data = ReadRawConfig(Options{MainThread: true})
	contains(t, data.KeyringProblem, "not answered yet")
	if data.Str("password") != "" {
		t.Fatal("empty")
	}
	close(unlocked2)
	waitReader(t)
	if raw().Str("password") != "changed in Seahorse" {
		t.Fatal("after")
	}
}

func TestAReadThatBeganBeforeASaveDoesNotBringTheOldSecretsBack(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	dropCache()
	unlocked := make(chan struct{})
	keyring.SetOnRead(func() { <-unlocked })
	results := make(chan string, 1)
	// A snippet's LoadConfig in a worker goroutine: it waits for the keyring ...
	go func() {
		c, _ := LoadConfig(Options{})
		results <- c.Password
	}()
	time.Sleep(200 * time.Millisecond)
	if keyring.Reads() != 1 {
		t.Fatal(keyring.Reads())
	}
	// ... while the settings save a new password.
	keyring.SetOnRead(nil)
	saveCfg(t, with(settings(), "password", "new"))
	close(unlocked)
	if got := <-results; got != "new" { // the save's, not what the old read found
		t.Fatalf("got %q", got)
	}
	if raw().Str("password") != "new" || keyring.Reads() != 1 { // the cache is the save's, no read after it
		t.Fatal("cache", keyring.Reads())
	}
}

func TestUnchangedSecretsAreNotWrittenAgain(t *testing.T) {
	// Each write is a D-Bus call, and an unlock prompt while the keyring is locked.
	keyring := setup(t)
	saveCfg(t, settings())
	n := len(SecretKeys)
	if keyring.Writes() != n {
		t.Fatal(keyring.Writes())
	}
	saveCfg(t, with(raw().Map, "hotkey", "<Super>c"))
	if keyring.Writes() != n { // none
		t.Fatal(keyring.Writes())
	}
	saveCfg(t, with(raw().Map, "password", "new", "github_token", ""))
	if keyring.Writes() != n+2 {
		t.Fatal(keyring.Writes())
	}
	eq(t, keyring.Secrets(), map[string]string{"password": "new", "ai_token": "t", "jupyter_password": "jp"}, "keyring")
	// What the keyring holds is unknown after a failed read: everything is written.
	dropCache()
	keyring.SetFail(true)
	if raw().Str("password") != "" {
		t.Fatal("empty")
	}
	keyring.SetFail(false)
	saveCfg(t, with(settings(), "password", "new"))
	if keyring.Writes() != 2*n+2 {
		t.Fatal(keyring.Writes())
	}
}

func TestSwitchingTheKeyringOffRemovesWhatAFailedSaveLeft(t *testing.T) {
	keyring := setup(t)
	// A save that failed at the second key: the first is in the keyring, config.json has no marker.
	writeConfig(t, settings())
	keyring.Set("password", "p")
	saveCfg(t, with(settings(), "use_keyring", false))
	if len(keyring.Secrets()) != 0 || onDisk(t)["password"] != "p" {
		t.Fatal(keyring.Secrets())
	}
}

func TestKeyringFailuresNameTheKeyring(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	dropCache()
	keyring.SetFail(true)
	_, err := LoadConfig(Options{})
	if err == nil || !strings.Contains(err.Error(), "system keyring: the keyring is locked") {
		t.Fatal(err)
	}
	// headless: the keyring may stay unreadable when other sources cover it.
	t.Setenv(PasswordEnv, "x")
	c, err := LoadConfig(Options{KeyringOptional: true})
	if err != nil || c.Password != "x" {
		t.Fatal(c.Password, err)
	}
}

func TestKeyringOnlyChangesShowAfterTheTTL(t *testing.T) {
	keyring := setup(t)
	saveCfg(t, settings())
	keyring.Set("password", "changed in Seahorse")
	if raw().Str("password") != "p" {
		t.Fatal("cached")
	}
	SecretTTL = 0
	if raw().Str("password") != "changed in Seahorse" {
		t.Fatal("expired")
	}
}

func TestTheMigrationDoesNotOverwriteASaveMeanwhile(t *testing.T) {
	keyring := setup(t)
	writeConfig(t, settings()) // plain text, to be migrated
	saveCfg(t, settings())
	writeConfig(t, with(readFile(), "ai_token", "plain"))

	var once sync.Once
	keyring.SetOnRead(func() { // the settings process saves while the keyring is read
		once.Do(func() {
			time.Sleep(10 * time.Millisecond) // a new mtime
			writeConfig(t, with(readFile(), "user", "saved meanwhile"))
		})
	})
	dropCache()
	if MigrateSecrets() {
		t.Fatal("must not migrate over a save")
	}
	disk := onDisk(t)
	if disk["user"] != "saved meanwhile" || disk["ai_token"] != "plain" {
		t.Fatal(disk)
	}
	if keyring.Secrets()["ai_token"] != "t" { // not overwritten with the old snapshot
		t.Fatal(keyring.Secrets())
	}
	keyring.SetOnRead(nil)
	if !MigrateSecrets() { // the next start moves it
		t.Fatal("second try")
	}
	if keyring.Secrets()["ai_token"] != "plain" {
		t.Fatal(keyring.Secrets())
	}
}

func TestTheMigrationWaitsForASaveInAnotherProgram(t *testing.T) {
	keyring := setup(t)
	writeConfig(t, settings()) // plain text, to be migrated
	stamp, data := FileStamp(), raw()
	result := make(chan bool, 1)
	release, err := saveLock() // the settings save: keyring first, then the file
	must(t, err)
	go func() {
		ok, _ := SaveRawConfigIf(data.Map, stamp)
		result <- ok
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-result:
		t.Fatal("did not wait")
	default:
	}
	if len(keyring.Secrets()) != 0 { // waits, writes nothing meanwhile
		t.Fatal(keyring.Secrets())
	}
	keyring.Set("ai_token", "saved meanwhile")
	writeConfig(t, with(settings(), "password", "", "ai_token", "", "jupyter_password", "", "github_token", "",
		"secret_store", "keyring", "user", "saved meanwhile"))
	release()
	select {
	case ok := <-result:
		if ok {
			t.Fatal("must not save over it")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hangs")
	}
	eq(t, keyring.Secrets(), map[string]string{"ai_token": "saved meanwhile"}, "keyring")
	if onDisk(t)["user"] != "saved meanwhile" {
		t.Fatal("file")
	}
}

func TestASaveGivesUpOnASaveThatHangs(t *testing.T) {
	keyring := setup(t)
	SaveLockWait = 200 * time.Millisecond
	release, err := saveLock()
	must(t, err)
	err = SaveRawConfig(settings())
	if err == nil || !strings.Contains(err.Error(), "another program is saving the settings") {
		t.Fatal(err)
	}
	release()
	if len(keyring.Secrets()) != 0 {
		t.Fatal(keyring.Secrets())
	}
	if _, err := os.Stat(paths.ConfigFile()); err == nil {
		t.Fatal("a file was written")
	}
	saveCfg(t, settings()) // free again
	if keyring.Secrets()["password"] != "p" {
		t.Fatal("password")
	}
}

func TestAFailedSaveForgetsTheCache(t *testing.T) {
	setup(t)
	saveCfg(t, settings())
	if cacheNil() {
		t.Fatal("a keyring save caches")
	}
	// The file cannot be written: its folder is a file.
	must(t, os.Remove(paths.ConfigFile()+".lock"))
	must(t, os.Rename(paths.ConfigFile(), paths.ConfigFile()+".bak"))
	must(t, os.Mkdir(paths.ConfigFile()+".tmp", 0o755)) // OpenFile(.tmp) fails: it is a directory
	if err := SaveRawConfig(with(settings(), "password", "new")); err == nil {
		t.Fatal("expected an error")
	}
	if !cacheNil() {
		t.Fatal("the cache must be dropped")
	}
}

func TestTrainingDataDefaultAndParsing(t *testing.T) {
	setup(t)
	base := MapOf("url", "http://chemotion.test", "user", "u", "password", "p",
		"ai_url", "http://ai.test/v1", "ai_model", "m", "ai_token", "t")
	saveCfg(t, base)
	if load(t).TrainingData {
		t.Fatal("default")
	}
	saveCfg(t, with(base, "training_data", true))
	if !load(t).TrainingData {
		t.Fatal("on")
	}
}

func TestCreatesTheExampleConfig(t *testing.T) {
	setup(t)
	if _, err := os.Stat(paths.ConfigFile()); err == nil {
		t.Fatal("exists already")
	}
	r := raw()
	if r.Str("url") != ExampleURL || r.Str("ai_model") != DefaultAIModel || r.Str("hotkey") != DefaultHotkey {
		t.Fatal("defaults")
	}
	if _, err := os.Stat(paths.ConfigFile()); err != nil {
		t.Fatal("the example config was not written")
	}
	_, err := LoadConfig(Options{})
	contains(t, err.Error(), "Chemotion URL")
}

func TestAnInvalidConfigFileReadsAsEmpty(t *testing.T) {
	setup(t)
	must(t, os.MkdirAll(paths.ConfigDir(), 0o755))
	for _, content := range []string{"{not json", "[1, 2]", "", `{"a": 1} trailing`} {
		must(t, os.WriteFile(paths.ConfigFile(), []byte(content), 0o600))
		if r := raw(); r.Str("url") != ExampleURL {
			t.Fatalf("%q: %v", content, r.Keys())
		}
	}
}

func TestStorageLocation(t *testing.T) {
	setup(t)
	if StorageLocationFor(true) != "system keyring" && paths.Windows == false {
		t.Fatal(StorageLocationFor(true))
	}
}

// config.py's save_setting raises when config.json cannot be read; writing it
// back then would leave only the one key.
func TestSaveSettingKeepsAnUnreadableFile(t *testing.T) {
	setup(t)
	saveCfg(t, settings())
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	file := paths.ConfigFile()
	before, err := os.ReadFile(file)
	must(t, err)
	must(t, os.Chmod(file, 0))
	t.Cleanup(func() { os.Chmod(file, 0o600) })
	if err := SaveSetting("dock_layout", MapOf("n", 1)); err == nil {
		t.Fatal("no error")
	}
	must(t, os.Chmod(file, 0o600))
	after, err := os.ReadFile(file)
	must(t, err)
	if string(after) != string(before) {
		t.Fatalf("config.json changed:\n%s", after)
	}
}

func TestChemotionToolSettings(t *testing.T) {
	setup(t)
	base := MapOf("url", "https://eln.example.org", "user", "u", "password", "p", "ai_url", "https://x/v1", "ai_model", "m", "ai_token", "t")
	for _, c := range []struct {
		set      []any
		tools    string
		extended bool
	}{
		{nil, "auto", false},
		{[]any{"chemotion_tools", "skill"}, "skill", false},
		{[]any{"chemotion_tools", " skill "}, "skill", false},
		{[]any{"chemotion_tools", "mcp"}, "auto", false},
		{[]any{"chemotion_tools", 5}, "auto", false},
		{[]any{"chemotion_extended_tools", true}, "auto", true},
	} {
		cfg, err := ConfigFromMap(with(base, c.set...))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ChemotionTools != c.tools || cfg.ChemotionExtendedTools != c.extended {
			t.Fatalf("%v: got %q %v", c.set, cfg.ChemotionTools, cfg.ChemotionExtendedTools)
		}
	}
	if Example().Str("chemotion_tools") != "auto" || Example().BoolDefault("chemotion_extended_tools", true) {
		t.Fatal("example defaults")
	}
}
