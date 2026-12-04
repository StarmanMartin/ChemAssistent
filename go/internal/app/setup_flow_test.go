package app

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

type releaseRunner struct{ *fakeRunner }

func (releaseRunner) ReleaseDir() string { return "~/.chemassistent/chemotionapi/v402.0.1" }

// G15 (T40, T41): the saved notebook starts with the setup cell (the ELN URL and the release folder,
// no credential), the user's message sits in its box, and the conversation reads back unchanged.
func TestSavedNotebookHasTheSetupCell(t *testing.T) {
	e := newEnv(t, toolTurn("Count", "result = 1"), fakeai.Turn{Content: "One."})
	e.cfg.Password, e.cfg.ChemotionToken = "pass-G15-secret", "token-G15-secret"
	e.deps.NewRunner = func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error) {
		return releaseRunner{e.runner}, nil
	}
	e.runner.run = func(ctx context.Context, req executor.Request) executor.Result {
		return executor.Result{OK: true, Stdout: "1\n"}
	}
	conv := e.start(StartOptions{Text: "How many?"})
	conv.Begin()
	_, pos := e.col.waitFor(isCardAdded, 0)
	conv.cardList()[0].Run("result = 1")
	e.col.waitFor(isTurnEnded("done"), pos)

	data, err := os.ReadFile(history.Path(conv.ID()))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := notebook.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	want := notebook.Setup{ELNURL: "http://eln.test", VerifyTLS: true, ReleaseDir: "~/.chemassistent/chemotionapi/v402.0.1"}
	if doc.Setup == nil || *doc.Setup != want {
		t.Fatalf("setup %+v", doc.Setup)
	}
	text := string(data)
	for _, leak := range []string{"G15-secret", e.cfg.AIToken + `"`} {
		if strings.Contains(text, leak) {
			t.Errorf("the notebook holds %q", leak)
		}
	}
	setupAt := strings.Index(text, `"role": "setup"`)
	userAt := strings.Index(text, `"role": "user"`)
	if setupAt < 0 || userAt < 0 || setupAt > userAt || !strings.Contains(text, "**🧑 You**") ||
		!strings.Contains(text, "ELN_URL = 'http://eln.test'") {
		t.Errorf("setup cell first, then the user's box")
	}
	if len(doc.Cards) != 1 || doc.Cards[0].Code != "result = 1" {
		t.Errorf("cards %+v", doc.Cards)
	}
	conv.Close()
	conv.Wait()
}
