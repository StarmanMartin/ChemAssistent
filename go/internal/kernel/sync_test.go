package kernel

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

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
