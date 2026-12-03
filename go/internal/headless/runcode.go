package headless

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
)

// codeRunner runs `run_code` snippets (the evals' setup, check and cleanup code) in a Chemotion kernel
// of its own, logged in, one at a time.
type codeRunner struct {
	runner Runner

	mu      sync.Mutex // guards timeout
	timeout time.Duration
}

// pyLiteral is s as a Python string literal.
func pyLiteral(s string) string { return strconv.QuoteToASCII(s) }

// withVariables puts `variables` (a dict) in front of code, on one line, so line numbers of errors
// move by one.
func withVariables(code string, variables json.RawMessage) string {
	text := "null"
	if len(variables) > 0 {
		text = string(variables)
	}
	return "variables = __import__('json').loads(" + pyLiteral(text) + ") or {}\n" + code
}

func (se *session) codeRunner(s *Server) (*codeRunner, *failure) {
	se.mu.Lock()
	defer se.mu.Unlock()
	if se.codeRun != nil {
		return se.codeRun, nil
	}
	cr := &codeRunner{}
	id := "run-code-" + newID()[:12]
	runner, err := s.deps.NewRunner(se.cfg, executor.ConversationInfo{ID: id, ExchangeDir: filepath.Join(se.exchangeDir, id)}, executor.Options{
		Tag: se.tag, Workspace: se.workspace, Checker: nil, Logger: s.log,
		LoadConfig: func() (config.Config, error) {
			cr.mu.Lock()
			defer cr.mu.Unlock()
			cfg := se.cfg
			if cr.timeout > 0 {
				cfg.ExecutionTimeout = int(cr.timeout.Seconds())
			}
			return cfg, nil
		}})
	if err != nil {
		kind := KindInternal
		if err == executor.ErrJupyterRequired {
			kind = KindJupyter
		}
		return nil, fail(kind, err.Error())
	}
	cr.runner = runner
	se.codeRun = cr
	return cr, nil
}

func (cr *codeRunner) close(ctx context.Context, log *slog.Logger) {
	if err := cr.runner.Close(ctx); err != nil {
		log.Warn("closing the run_code kernel", "error", err)
	}
	if r, ok := cr.runner.(remover); ok {
		if err := r.RemoveFolder(ctx); err != nil {
			log.Debug("removing the run_code folder", "error", err)
		}
	}
}

type runCodeParams struct {
	Code      string          `json:"code"`
	Variables json.RawMessage `json:"variables"`
	TimeoutS  float64         `json:"timeout_s"`
}

func (s *Server) runCode(ctx context.Context, raw json.RawMessage) (any, *failure) {
	sess, f := s.session()
	if f != nil {
		return nil, f
	}
	var p runCodeParams
	if f := decode(raw, &p); f != nil {
		return nil, f
	}
	if s.isStopped() { // the input ended while this request waited in line: do not touch the ELN
		return nil, fail(KindStopped, "The program is shutting down.")
	}
	cr, f := sess.codeRunner(s)
	if f != nil {
		return nil, f
	}
	cr.mu.Lock()
	cr.timeout = time.Duration(p.TimeoutS * float64(time.Second))
	cr.mu.Unlock()
	res := cr.runner.Run(ctx, executor.Request{Purpose: "run_code", Code: withVariables(p.Code, p.Variables), Target: executor.TargetChemotion})
	result := res.Result
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	return map[string]any{"ok": res.OK, "result": result, "stdout": res.Stdout, "error": res.Error}, nil
}
