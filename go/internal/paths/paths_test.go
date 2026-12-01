package paths

import (
	"path/filepath"
	"testing"
)

func TestEnvironmentRedirectsEverything(t *testing.T) {
	if Windows {
		t.Skip("XDG variables are Linux only")
	}
	config, state := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_RUNTIME_DIR", "")
	cases := map[string]string{
		ConfigFile():   filepath.Join(config, AppName, "config.json"),
		HistoryDir():   filepath.Join(state, AppName, "history"),
		TrainingDir():  filepath.Join(state, AppName, "training"),
		LessonsFile():  filepath.Join(state, AppName, "lessons.md"),
		JobsFile():     filepath.Join(state, AppName, "jobs.json"),
		ExchangeDir():  filepath.Join(state, AppName, "exchange"),
		DownloadsDir(): filepath.Join(state, AppName, "downloads"),
		SocketPath():   filepath.Join(state, AppName, AppName+".sock"),
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestWorkspaceDirIsNeverTheWorkingDirectory(t *testing.T) {
	t.Setenv("CHEMASSISTENT_WORKSPACE", "")
	if got := WorkspaceDir(); filepath.Base(got) != "workspace" || got == "workspace" {
		t.Errorf("%s", got)
	}
	t.Setenv("CHEMASSISTENT_WORKSPACE", "/x/ws")
	if WorkspaceDir() != "/x/ws" {
		t.Error(WorkspaceDir())
	}
}
