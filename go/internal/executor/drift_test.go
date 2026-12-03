package executor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pythonString is the value of `NAME = """\ ... """` in a Python source (a non-raw triple-quoted
// string whose first line break is escaped), without starting Python.
func pythonString(t *testing.T, source, name string) string {
	t.Helper()
	marker := "\n" + name + ` = """\` + "\n"
	start := strings.Index(source, marker)
	if start < 0 {
		t.Fatalf("%s not found", name)
	}
	body := source[start+len(marker):]
	end := strings.Index(body, "\n\"\"\"\n")
	if end < 0 {
		t.Fatalf("end of %s not found", name)
	}
	body = body[:end+1]
	var out strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' || i+1 >= len(body) {
			out.WriteByte(c)
			continue
		}
		i++
		switch body[i] {
		case '\\', '\'', '"':
			out.WriteByte(body[i])
		case 'n':
			out.WriteByte('\n')
		case 't':
			out.WriteByte('\t')
		case '\n':
		default:
			out.WriteByte('\\')
			out.WriteByte(body[i])
		}
	}
	return out.String()
}

// jupyter/py/*.py are the code strings of jupyter.py (PREAMBLE, JOB_RUNNER): a change in the Python
// app that Go does not follow fails here (the Go tests never start Python).
func TestJupyterPyFilesEqualJupyterPy(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "compat", "python") // frozen copy of the Python app
	source, err := os.ReadFile(filepath.Join(root, "jupyter.py"))
	if err != nil {
		t.Skipf("jupyter.py is not next to go/ (%v)", err)
	}
	for name, file := range map[string]string{"PREAMBLE": "preamble.py", "JOB_RUNNER": "job_runner.py"} {
		want := pythonString(t, string(source), name)
		got, err := os.ReadFile(filepath.Join("..", "jupyter", "py", file))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("go/internal/jupyter/py/%s differs from %s in jupyter.py", file, name)
		}
	}
}
