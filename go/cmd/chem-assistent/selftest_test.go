package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
)

// The self-test points the folders at throwaway ones itself; t.Setenv makes the test restore them.
func isolateDirs(t *testing.T) {
	t.Helper()
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(name, t.TempDir())
	}
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
}

func TestSelfTestWithoutGTK(t *testing.T) {
	isolateDirs(t)
	keystoretest.Install(t) // the self-test installs its own in-memory keyring; this one restores the state
	if code := runSelfTest([]string{"--no-gtk"}); code != 0 {
		t.Fatalf("self-test exit code %d", code)
	}
}

func TestCheckDataReadsTheUsersFiles(t *testing.T) {
	isolateDirs(t)
	keystoretest.Install(t)
	if err := os.MkdirAll(os.Getenv("XDG_CONFIG_HOME")+"/chem-assistent", 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := checkData(&out); code != 0 {
		t.Fatal(code)
	}
	var report map[string]any
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	for _, key := range []string{"config_keys", "secrets", "ai_token_sha256", "conversation_ids", "lesson_keys"} {
		if _, ok := report[key]; !ok {
			t.Fatalf("no %q in %s", key, out.String())
		}
	}
}
