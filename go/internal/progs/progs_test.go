package progs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

// windowsEnv is the Windows rules over a throwaway profile (the files are plain files: no exec bit).
func windowsEnv(t *testing.T) (Env, string) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{
		"APPDATA":      filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA": filepath.Join(home, "AppData", "Local"),
		"PATH":         filepath.Join(home, "bin1") + string(os.PathListSeparator) + filepath.Join(home, "bin2"),
	}
	return Env{OS: "windows", Getenv: func(k string) string { return env[k] }, Home: home}, home
}

func touch(t *testing.T, path string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte("x"), 0o644))
}

func TestFindWindowsRules(t *testing.T) {
	env, home := windowsEnv(t)
	if env.Find("codex") != "" || env.Find("") != "" {
		t.Fatal("found something")
	}
	// npm's global folder: the sh script without an extension is no program; the .cmd shim is.
	npm := filepath.Join(home, "AppData", "Roaming", "npm")
	touch(t, filepath.Join(npm, "codex"))
	touch(t, filepath.Join(npm, "codex.ps1"))
	touch(t, filepath.Join(npm, "codex.cmd"))
	if got := env.Find("codex"); got != filepath.Join(npm, "codex.cmd") {
		t.Fatalf("npm shim: %q", got)
	}
	// An extension in the name is used as it is.
	if got := env.Find("codex.cmd"); got != filepath.Join(npm, "codex.cmd") {
		t.Fatalf("with extension: %q", got)
	}
	// The PATH comes first, and PATHEXT decides the order (.exe before .cmd by default: .COM;.EXE;.BAT;.CMD).
	bin1 := filepath.Join(home, "bin1")
	touch(t, filepath.Join(bin1, "codex.cmd"))
	touch(t, filepath.Join(bin1, "codex.exe"))
	if got := env.Find("codex"); got != filepath.Join(bin1, "codex.exe") {
		t.Fatalf("PATH, .exe first: %q", got)
	}
	env.PathExt = ".CMD;.EXE"
	if got := env.Find("codex"); got != filepath.Join(bin1, "codex.cmd") {
		t.Fatalf("PATHEXT order: %q", got)
	}
	// A full path without the extension, and with ~.
	if got := env.Find(filepath.Join(npm, "codex")); got != filepath.Join(npm, "codex.cmd") {
		t.Fatalf("path without extension: %q", got)
	}
	// The native installer, scoop, winget links, Programs\claude.
	for rel, name := range map[string]string{
		filepath.Join(".local", "bin"):                                    "claude-native",
		filepath.Join("scoop", "shims"):                                   "scooped",
		filepath.Join("AppData", "Local", "Programs", "claude"):           "claude-prog",
		filepath.Join("AppData", "Local", "Microsoft", "WinGet", "Links"): "winget-tool",
	} {
		touch(t, filepath.Join(home, rel, name+".exe"))
		if got := env.Find(name); got != filepath.Join(home, rel, name+".exe") {
			t.Fatalf("%s: %q", name, got)
		}
	}
	// A missing APPDATA does not make relative paths out of the list.
	bare := Env{OS: "windows", Getenv: func(string) string { return "" }, Home: home}
	if bare.Find("nothing-at-all") != "" {
		t.Fatal("found")
	}
}

func TestUnixFindUnchangedByEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix rules")
	}
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "tool"), []byte("#!/bin/sh\n"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0o644))
	env := Env{OS: "linux", Getenv: func(k string) string {
		if k == "PATH" {
			return dir
		}
		return ""
	}, Home: dir}
	t.Setenv("PATH", dir)
	if env.Find("tool") != filepath.Join(dir, "tool") || env.Find("plain") != "" || env.Find("tool.exe") != "" {
		t.Fatal("exec bit rules")
	}
}

func TestBatchQuoting(t *testing.T) {
	// cross-spawn's two escaping levels: MSVCRT quoting, then every cmd metacharacter (and the carets of
	// the first level) with ^, twice.
	cases := map[string]string{
		"plain":      `^^^"plain^^^"`,
		"with space": `^^^"with^^^ space^^^"`,
		`say "hi"`:   `^^^"say^^^ \^^^"hi\^^^"^^^"`,
		`a&b|c`:      `^^^"a^^^&b^^^|c^^^"`,
		`C:\dir\`:    `^^^"C:\dir\\^^^"`,
		`k=["v"]`:    `^^^"k=^^^[\^^^"v\^^^"^^^]^^^"`,
		"":           `^^^"^^^"`,
		`50%`:        `^^^"50^^^%^^^"`,
	}
	for in, want := range cases {
		if got := BatchArg(in); got != want {
			t.Errorf("BatchArg(%q) = %s, want %s", in, got, want)
		}
	}
	line := BatchCommandLine(`C:\Windows\System32\cmd.exe`, `C:\Users\me\AppData\Roaming\npm\codex.cmd`, []string{"exec", "--json", "-"})
	want := `"C:\Windows\System32\cmd.exe" /d /s /c ""C:\Users\me\AppData\Roaming\npm\codex.cmd" ` +
		BatchArg("exec") + " " + BatchArg("--json") + " " + BatchArg("-") + `"`
	if line != want {
		t.Fatalf("%s", line)
	}
	if !IsBatch(`x\codex.CMD`) || !IsBatch("a.bat") || IsBatch("a.exe") || IsBatch("codex") {
		t.Fatal("IsBatch")
	}
}

func TestRunAndStartDetached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	out, err := Run(context.Background(), 5*time.Second, "sh", "-c", "echo out; echo err >&2; exit 3")
	if err != nil || out.Code != 3 || strings.TrimSpace(out.Stdout) != "out" || strings.TrimSpace(out.Stderr) != "err" {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := Run(context.Background(), time.Second, "/nonexistent/prog"); err == nil {
		t.Fatal("a program that cannot start must be an error")
	}
	if _, err := Run(context.Background(), 100*time.Millisecond, "sleep", "5"); err == nil {
		t.Fatal("timeout must be an error")
	}
	marker := filepath.Join(t.TempDir(), "started")
	must(t, StartDetached("sh", []string{"-c", "echo ok > " + marker}, ""))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the detached program did not run")
}

func TestBatchCommandLineDropsQuotesFromTheProgram(t *testing.T) {
	line := BatchCommandLine(`C:\Windows\System32\cmd.exe`, `C:\x\a" & calc & ".cmd`, nil)
	if want := `"C:\Windows\System32\cmd.exe" /d /s /c ""C:\x\a & calc & .cmd""`; line != want {
		t.Fatalf("got  %s\nwant %s", line, want)
	}
}
