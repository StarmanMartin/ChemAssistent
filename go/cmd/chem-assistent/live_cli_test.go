package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/cliagent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// TestLiveRealCLIs is G6's acceptance: the REAL Claude Code and Codex run one short turn each and
// call execute_python through the Go bridge, which hands it to the (stubbed) app over ipc. It costs
// the owner's CLI quota, so it runs only with CHEMASSISTENT_REAL_CLI=1 (owner approval, 2026-12-02).
// No ELN, no Jupyter, nothing on the desktop: config/state/workspace are temp dirs, the app is a stub.
func TestLiveRealCLIs(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_REAL_CLI") != "1" {
		t.Skip("set CHEMASSISTENT_REAL_CLI=1 to run the real claude and codex (costs quota)")
	}
	for _, cli := range []string{"claude", "codex"} {
		t.Run(cli, func(t *testing.T) {
			if cliagent.FindCommand(cli) == "" {
				t.Skipf("%s is not installed", cli)
			}
			root := isolate(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			workspace := filepath.Join(root, "workspace")
			if err := os.MkdirAll(workspace, 0o755); err != nil {
				t.Fatal(err)
			}
			app, server := startApp(t)
			c := &chain{app: app}
			c.agent = cliagent.New(cliagent.Options{
				Config:       config.Config{Agent: cli, AgentCommand: cli},
				SystemPrompt: "You are a test harness. Do exactly what the user asks, nothing else.",
				AutoRun:      "off", Address: server.Address(), Token: server.Token(),
				Workspace: workspace, StateDir: filepath.Join(root, "state"),
				Bridge: []string{exe, "mcp-bridge"},
				OnEvent: func(kind string, data any) {
					c.mu.Lock()
					defer c.mu.Unlock()
					if kind == "text" {
						c.text.WriteString(data.(string))
						return
					}
					c.events = append(c.events, kind)
					if kind == "error" {
						c.text.WriteString("ERROR: " + data.(string))
					}
				},
			})
			c.app.answer = func(context.Context, execCall) string {
				return "Ran the code.\nOutput:\nlive-check-ok\nresult: 42"
			}
			done := make(chan struct{})
			go func() {
				c.agent.Send("Call the execute_python tool exactly once, with the purpose \"live check\" "+
					"and the code `result = 42`. Then reply with one short sentence that quotes the tool's output.", nil)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(4 * time.Minute):
				c.agent.Cancel()
				t.Fatal("the CLI did not finish within 4 minutes")
			}
			c.mu.Lock()
			events, text := append([]string(nil), c.events...), c.text.String()
			c.mu.Unlock()
			t.Logf("%s answered: %q (events %v)", cli, text, events)
			calls := c.app.recorded()
			if len(calls) == 0 {
				t.Fatalf("%s never reached the app through the bridge (events %v, text %q)", cli, events, text)
			}
			if calls[0].session != c.agent.SessionToken() || calls[0].target != "chemotion" ||
				!strings.Contains(calls[0].code, "result = 42") {
				t.Fatalf("app call: %+v", calls[0])
			}
			if len(events) == 0 || events[len(events)-1] != "done" {
				t.Fatalf("events %v, text %q", events, text)
			}
			if c.agent.Session() == "" {
				t.Errorf("no %s session id recorded (resume would not work)", cli)
			}
		})
	}
}
