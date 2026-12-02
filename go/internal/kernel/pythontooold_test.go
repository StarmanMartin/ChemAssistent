package kernel

import (
	"strings"
	"testing"
)

// The pip output of a real JupyterLab whose kernel runs Python 3.13 (2026-12-02).
const pipRefusal = `ERROR: Ignored the following versions that require a different python version: 402.0.0 Requires-Python >=3.14,<3.15; 402.0.1 Requires-Python >=3.14,<3.15
ERROR: Could not find a version that satisfies the requirement chemotion-api==402.0.1 (from versions: 0.3.3, 211.0.1, 312.0.1)
ERROR: No matching distribution found for chemotion-api==402.0.1`

func TestPythonTooOld(t *testing.T) {
	got := PythonTooOld("v402.0.1", "3.13.5", pipRefusal)
	for _, want := range []string{"chemotion_api v402.0.1 needs Python 3.14 or newer", "runs Python 3.13.5", "jupyter-container start"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if PythonTooOld("v402.0.1", "3.13.5", "ERROR: network unreachable") != "" {
		t.Error("another pip failure became the Python message")
	}
	if !strings.Contains(PythonTooOld("v402.0.1", "", pipRefusal), "runs Python an older version") {
		t.Error("no kernel version")
	}
}
