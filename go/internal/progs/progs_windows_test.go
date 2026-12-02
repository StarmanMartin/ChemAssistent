//go:build windows

package progs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The helper: this test binary started through a .cmd shim writes the arguments it got. Only CI runs it
// (Windows): it proves that Command passes quotes, braces, spaces, & | ^ % to a program behind a .cmd
// shim unchanged, the case Go's os/exec refuses and cmd.exe mangles.
func TestMain(m *testing.M) {
	if out := os.Getenv("PROGS_ARGS_OUT"); out != "" {
		raw, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(out, raw, 0o644)
		return
	}
	os.Exit(m.Run())
}

func TestCommandPassesArgumentsThroughACmdShim(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "my tool.cmd") // a space in the path too
	body := "@echo off\r\n\"" + os.Args[0] + "\" %*\r\n"
	if err := os.WriteFile(shim, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "args.json")
	args := []string{
		"exec", "--json", "-",
		`-c`, `mcp_servers.chemotion.args=["--session-file", "C:\Users\me\x y\session.json"]`,
		`say "hi" & echo pwned | more`,
		`50% done`, `a^b`, `(x)`, `trailing\`, "", `x<y>z`,
	}
	cmd := Command(shim, args...)
	cmd.Env = append(os.Environ(), "PROGS_ARGS_OUT="+out)
	if res, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, res)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("arguments changed:\n got %q\nwant %q", got, args)
	}
}
