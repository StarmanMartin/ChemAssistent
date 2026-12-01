package eln

import (
	"reflect"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
)

// The default LoadConfig/SaveSetting use the real config package; here on throwaway
// folders and an in-memory keyring (never the user's).
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv(config.PasswordEnv, "")
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	keystoretest.Install(t)
}

func TestDefaultsReadAndSaveTheRealConfig(t *testing.T) {
	isolate(t)
	f := newFake(t, "4.0.2")
	s := NewSource(Options{Installed: func() string { return "" }})
	_, err := s.Collections(bg)
	wantError(t, err, "not set up yet")

	data := config.NewMap()
	data.Set("url", f.URL)
	data.Set("user", "ann")
	data.Set("password", "pw")
	if err := config.SaveRawConfig(data); err != nil {
		t.Fatal(err)
	}
	types, err := s.Types(bg)
	if err != nil || len(types) == 0 {
		t.Fatalf("%v %v", err, types)
	}
	if err := s.SaveTypes([]string{"reaction"}, []string{"sample", "reaction"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"reaction", "research_plan", "wellplate", "screen"}; !reflect.DeepEqual(cfg.ExplorerTypes, want) {
		t.Fatalf("saved %v", cfg.ExplorerTypes)
	}
	// The next request reads it afresh.
	types, _ = s.Types(bg)
	shown := map[string]bool{}
	for _, ty := range types {
		shown[ty.Name] = ty.Shown
	}
	if shown["sample"] || !shown["reaction"] {
		t.Fatalf("%v", shown)
	}
	// The token of the config is used first.
	f.apiTokens["chemtoken_cfg"] = true
	data = config.ReadRawConfig(config.Options{}).Map
	data.Set("chemotion_token", "chemtoken_cfg")
	data.Set("password", "")
	data.Set("user", "")
	if err := config.SaveRawConfig(data); err != nil {
		t.Fatal(err)
	}
	posts := f.posts
	if _, err := s.Collections(bg); err != nil || f.posts != posts {
		t.Fatalf("%v posts %d -> %d", err, posts, f.posts)
	}
}
