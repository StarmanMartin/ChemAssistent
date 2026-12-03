package kernel

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The py/ files copy Python source of the repository; these tests fail when
// one of the originals changed and the copy was not updated.

func repoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "compat", "python", name)) // frozen copy of the Python app
	if err != nil {
		t.Skip(name + " is not next to the Go module: " + err.Error())
	}
	return string(b)
}

func between(t *testing.T, text, from, to string) string {
	t.Helper()
	i := strings.Index(text, from)
	j := strings.Index(text, to)
	if i < 0 || j < i {
		t.Fatalf("markers %q .. %q not found", from, to)
	}
	return text[i:j]
}

var blankRuns = regexp.MustCompile(`\n{3,}`)

func norm(s string) string { return strings.TrimSpace(blankRuns.ReplaceAllString(s, "\n\n")) }

func TestReadOnlyPyIsAgentsGuard(t *testing.T) {
	want := norm(between(t, repoFile(t, "agent.py"), "MUTATING_CALLS = {", "def view_page("))
	if !strings.Contains(norm(PySource("readonly.py")), want) {
		t.Fatal("py/readonly.py differs from agent.py's MUTATING_CALLS .. looks_read_only block; copy it again")
	}
	if !strings.HasPrefix(strings.TrimSpace(strings.SplitN(PySource("readonly.py"), "\nimport ast", 2)[0]), "#") {
		t.Fatal("readonly.py must start with its comment")
	}
}

func TestPreamblePyIsRunnersCode(t *testing.T) {
	want := norm(between(t, repoFile(t, "chemotion_runner.py"), "MAX_ITEMS = 500", "def run(request"))
	if !strings.Contains(norm(PySource("preamble.py")), want) {
		t.Fatal("py/preamble.py differs from chemotion_runner.py's MAX_ITEMS .. login() block; copy it again")
	}
}

func TestAPIRefPyIsGenAPIReference(t *testing.T) {
	want := norm(between(t, repoFile(t, "gen_api_reference.py"), "DIRECTIVE = ", "def main("))
	if !strings.Contains(norm(PySource("apiref.py")), want) {
		t.Fatal("py/apiref.py differs from gen_api_reference.py (DIRECTIVE .. build()); copy it again")
	}
}

// Python is not available to the tests, so the .py files are only checked for
// the properties the Go side relies on.
func TestPyFilesDefineWhatGoCalls(t *testing.T) {
	cases := map[string][]string{
		"preamble.py":  {"def _ca_setup(", "def _ca_login(", "def _ca_run(", "def _ca_alive(", "def login(", "def to_jsonable("},
		"provision.py": {"def _ca_provision("},
		"readonly.py":  {"def _ca_readonly(", "def looks_read_only("},
		"codecheck.py": {"def _ca_codecheck("},
		"apiref.py":    {"def _ca_apiref(", "def build("},
	}
	for file, defs := range cases {
		src := PySource(file)
		for _, d := range defs {
			if !strings.Contains(src, d) {
				t.Errorf("%s lacks %s", file, d)
			}
		}
		if strings.Contains(src, "\t") {
			t.Errorf("%s has tabs", file)
		}
	}
	// a fresh namespace per snippet: the snippet is exec'd in a new dict, not in the kernel's globals
	pre := PySource("preamble.py")
	if !strings.Contains(pre, `namespace = {"__name__": "__chemotion__", "instance": _ca_instance}`) ||
		!strings.Contains(pre, "exec(compiled, namespace)") {
		t.Fatal("preamble.py does not use a fresh namespace per snippet")
	}
	// nothing prints or returns the credentials
	for _, bad := range []string{`print(payload`, `"password": payload`, "repr(payload"} {
		if strings.Contains(pre, bad) {
			t.Fatalf("preamble.py leaks credentials: %s", bad)
		}
	}
}

// Go never starts Python or any other program from this package.
func TestNoProcessesStarted(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			if imp.Path.Value == `"os/exec"` {
				t.Fatalf("%s imports os/exec", f)
			}
		}
	}
}

func unpackDocs(t *testing.T, payload string) map[string]string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(zr)
	var m map[string]string
	if err := json.Unmarshal(text, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
