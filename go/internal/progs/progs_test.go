package progs

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Unix install dirs (~/.local/bin, asdf, nvm with shell scripts); Windows lookup is G7's installer work")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("PATH", "")
	if Find("definitely-not-installed") != "" || Find("") != "" || Find("/nonexistent/x") != "" {
		t.Fatal("found something")
	}
	if FindOrSelf("nothing-here") != "nothing-here" {
		t.Fatal("FindOrSelf")
	}
	bin := dir + "/.local/bin"
	must(t, os.MkdirAll(bin, 0o755))
	must(t, os.WriteFile(bin+"/mytool", []byte("#!/bin/sh\n"), 0o755))
	if got := Find("mytool"); got != bin+"/mytool" {
		t.Fatalf("%q", got)
	}
	if got := Find("~/.local/bin/mytool"); got != bin+"/mytool" {
		t.Fatalf("%q", got)
	}
	shims := dir + "/.asdf/shims"
	must(t, os.MkdirAll(shims, 0o755))
	must(t, os.WriteFile(shims+"/claude", []byte("#!/bin/sh\n"), 0o755))
	if got := Find("claude"); got != shims+"/claude" {
		t.Fatalf("asdf shims: %q", got)
	}
	for _, v := range []string{"v20.1.0", "v22.0.0"} {
		d := dir + "/.nvm/versions/node/" + v + "/bin"
		must(t, os.MkdirAll(d, 0o755))
		must(t, os.WriteFile(d+"/npx", []byte("#!/bin/sh\n"), 0o755))
	}
	if got := Find("npx"); got != dir+"/.nvm/versions/node/v22.0.0/bin/npx" {
		t.Fatalf("newest first: %q", got)
	}
}

func TestChildEnv(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	// An absolute path on every platform (/opt/... has no drive on Windows, so it is not absolute there).
	program := filepath.Join(t.TempDir(), "bin", "tool")
	env := ChildEnv(program)
	count := 0
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			count++
			if !strings.HasPrefix(kv, "PATH="+filepath.Dir(program)+string(os.PathListSeparator)+"/usr/bin") {
				t.Fatalf("%q", kv)
			}
		}
	}
	if count != 1 {
		t.Fatalf("PATH entries: %d", count)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
