package app

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

func TestOneCheckerForAllConversationsAndANewOneWhenTheServerChanges(t *testing.T) {
	e := newEnv(t)
	var made atomic.Int32
	e.deps.NewChecker = func(config.Config) Checker { made.Add(1); return fakeChecker{} }
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(time.Second) })
	a := e.app.checkerFor(e.cfg)
	b := e.app.checkerFor(e.cfg)
	if a == nil || a != b || made.Load() != 1 {
		t.Fatalf("made %d checkers", made.Load())
	}
	other := e.cfg
	other.JupyterURL = "http://other.test"
	if e.app.checkerFor(other) == nil || made.Load() != 2 {
		t.Fatalf("made %d checkers after the server changed", made.Load())
	}
	off := e.cfg
	off.JupyterURL = ""
	if e.app.checkerFor(off) != nil {
		t.Fatal("a checker without JupyterLab")
	}
}

func TestCloseCurrent(t *testing.T) {
	e := newEnv(t)
	conv := e.start(StartOptions{Empty: true})
	conv.Begin()
	e.app.CloseCurrent()
	conv.Wait()
	if e.app.Current() != nil || !conv.IsClosed() {
		t.Fatal("still open")
	}
	e.app.CloseCurrent() // nothing open: nothing happens
}
