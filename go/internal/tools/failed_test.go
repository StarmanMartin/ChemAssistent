package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Answer.Failed tells an error answer from a file that merely starts with
// "Error: " (the loop emits the "tool" event only for a call that worked).
func TestAnswerFailedIsTheErrorNotTheText(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "log.txt"), []byte("Error: in the file itself\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSandbox(workspace, "", false, "")
	ok := s.Call("read_file", map[string]any{"path": "log.txt"})
	if !ok.Handled || ok.Failed {
		t.Fatalf("a file starting with Error: is no failure: %+v", ok)
	}
	missing := s.Call("read_file", map[string]any{"path": "missing.txt"})
	if !missing.Failed || missing.Text[:7] != "Error: " {
		t.Fatalf("a missing file is a failure: %+v", missing)
	}
}

// outsideFile is an existing absolute path outside every root, on Linux and
// Windows alike (/etc/... has no drive on Windows, so it is not absolute there).
func outsideFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hostname")
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// grep's description names RE2 (owner decision): the compat test maps exactly
// this text back to Python's, so it must be there.
func TestGrepDescribesRE2(t *testing.T) {
	for _, tool := range ReadOnlyTools() {
		if ToolName(tool) == "grep" {
			text := dumps(t, tool)
			if !strings.Contains(text, "("+GrepSyntax+", case-insensitive)") || strings.Contains(text, PythonGrepSyntax) {
				t.Fatal(text)
			}
			return
		}
	}
	t.Fatal("no grep tool")
}
