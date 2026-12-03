// Package progs finds the programs the app starts for the user: the CLI
// agents (`claude`, `codex`) and MCP stdio servers (cli_agent.find_command,
// child_env), starts them correctly on Windows (npm's .cmd shims go through cmd.exe with the quoting
// that cross-spawn uses) and runs the few short helper programs of the settings (systemctl). The
// packages that start the user's long-running programs are cliagent and mcp (through Command).
package progs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

// SearchDirs are where installers put programs a systemd user service does
// not have on its short PATH (cli_agent.SEARCH_DIRS).
var SearchDirs = []string{
	"~/.local/bin", "~/.claude/local", "~/.npm-global/bin", "~/.bun/bin", "~/.volta/bin",
	"~/.nvm/versions/node/*/bin", "~/.asdf/shims", "/usr/local/bin", "/opt/homebrew/bin",
	"~/AppData/Roaming/npm", "~/AppData/Local/Programs/claude",
}

// Env is what Find needs from the system; tests give another one (Windows rules on any platform).
type Env struct {
	// OS is "windows" for the Windows rules (PATHEXT, %APPDATA%\npm, ...), anything else: Unix.
	OS      string
	Getenv  func(string) string
	Home    string
	PathExt string // PATHEXT (windows); empty = DefaultPathExt
}

// DefaultPathExt is Windows' default PATHEXT.
const DefaultPathExt = ".COM;.EXE;.BAT;.CMD"

// SystemEnv is the running system.
func SystemEnv() Env {
	home, _ := os.UserHomeDir()
	return Env{OS: runtime.GOOS, Getenv: os.Getenv, Home: home, PathExt: os.Getenv("PATHEXT")}
}

func (e Env) windows() bool { return e.OS == "windows" }

func (e Env) expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if e.Home != "" {
			return filepath.Join(e.Home, p[1:])
		}
	}
	return p
}

// windowsDirs are where Windows installers put the CLIs besides the PATH: npm's global folder (a
// .cmd shim per program), the native Claude Code installer, scoop, winget, pnpm, bun, volta, Node.js
// and chocolatey. The user profile's AppData folders come from the environment (they can be moved).
func (e Env) windowsDirs() []string {
	var dirs []string
	add := func(base string, parts ...string) {
		if base != "" {
			dirs = append(dirs, filepath.Join(append([]string{base}, parts...)...))
		}
	}
	appData, local := e.Getenv("APPDATA"), e.Getenv("LOCALAPPDATA")
	add(appData, "npm")
	add(local, "Programs", "claude")
	add(local, "Programs", "claude-code")
	add(local, "Programs", "Codex")
	add(local, "Microsoft", "WinGet", "Links")
	add(local, "pnpm")
	add(e.Home, ".local", "bin")
	add(e.Home, ".claude", "local")
	add(e.Home, "scoop", "shims")
	add(e.Getenv("SCOOP"), "shims")
	add(e.Home, ".bun", "bin")
	add(e.Home, ".volta", "bin")
	add(e.Getenv("ProgramFiles"), "nodejs")
	add(e.Getenv("ProgramData"), "chocolatey", "bin")
	return dirs
}

// extensions are the PATHEXT entries, lower case with the dot.
func (e Env) extensions() []string {
	raw := e.PathExt
	if raw == "" {
		raw = DefaultPathExt
	}
	var exts []string
	for _, ext := range strings.Split(raw, ";") {
		if ext = strings.ToLower(strings.TrimSpace(ext)); ext != "" {
			exts = append(exts, ext)
		}
	}
	return exts
}

// which looks for command in one folder (shutil.which(command, path=folder)): Unix an executable
// file; Windows the name with one of the PATHEXT extensions (the name as it is when it has one).
func (e Env) which(folder, command string) string {
	if !e.windows() {
		if found, err := exec.LookPath(filepath.Join(folder, command)); err == nil {
			return found
		}
		return ""
	}
	candidates := []string{}
	ext := strings.ToLower(filepath.Ext(command))
	hasExt := false
	for _, known := range e.extensions() {
		if ext == known {
			hasExt = true
		}
	}
	if hasExt {
		candidates = append(candidates, command)
	} else {
		for _, known := range e.extensions() {
			candidates = append(candidates, command+known)
		}
	}
	for _, name := range candidates {
		full := filepath.Join(folder, name)
		if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() {
			return full
		}
	}
	return ""
}

func (e Env) pathFolders() []string {
	var folders []string
	for _, f := range filepath.SplitList(e.Getenv("PATH")) {
		if f = strings.Trim(strings.TrimSpace(f), `"`); f != "" {
			folders = append(folders, f)
		}
	}
	return folders
}

// Find is the full path of a program (cli_agent.find_command): command itself
// if it is a path (only if it is a file), else found on the PATH or in the
// usual install locations (newest node first); "" if not found.
func Find(command string) string { return SystemEnv().Find(command) }

// Find is Find for this environment.
func (e Env) Find(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	path := e.expand(command)
	if filepath.Dir(path) != "." {
		if e.windows() { // "C:\npm\codex" means codex.cmd (the extensionless file is npm's sh script)
			if found := e.which(filepath.Dir(path), filepath.Base(path)); found != "" {
				return found
			}
		}
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path
		}
		return ""
	}
	if e.windows() {
		for _, folder := range e.pathFolders() {
			if found := e.which(folder, command); found != "" {
				return found
			}
		}
	} else if found, err := exec.LookPath(command); err == nil {
		return found
	}
	patterns := SearchDirs
	if e.windows() {
		patterns = append(append([]string(nil), e.windowsDirs()...), SearchDirs...)
	}
	for _, pattern := range patterns {
		folders, _ := filepath.Glob(e.expand(pattern))
		sort.Sort(sort.Reverse(sort.StringSlice(folders)))
		for _, folder := range folders {
			if found := e.which(folder, command); found != "" {
				return found
			}
		}
	}
	return ""
}

// FindOrSelf is Find, or the command itself when unknown (the start then
// fails with the system's message).
func FindOrSelf(command string) string {
	if found := Find(command); found != "" {
		return found
	}
	return command
}

// ChildEnv is the environment for a started program: os.Environ with the
// program's own folder first on the PATH (an npm install under nvm starts
// `node` from there).
func ChildEnv(program string) []string {
	env := os.Environ()
	if !filepath.IsAbs(program) {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+filepath.Dir(program)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// --- starting programs ---------------------------------------------------------------------------

// IsBatch reports whether program is a .cmd/.bat file (an npm shim on Windows): such a file runs
// through cmd.exe, and Go's os/exec refuses (since Go 1.22) to pass arguments with special characters
// to it, so Command builds the command line itself.
func IsBatch(program string) bool {
	ext := strings.ToLower(filepath.Ext(program))
	return ext == ".cmd" || ext == ".bat"
}

var (
	quoteBackslashes = regexp.MustCompile(`(\\*)"`)
	trailingSlashes  = regexp.MustCompile(`(\\+)$`)
	cmdMeta          = regexp.MustCompile("([()\\][%!^\"`<>&|;, *?])")
)

// BatchArg escapes one argument for a .cmd shim like cross-spawn (the npm ecosystem's way): first for
// the program the shim starts (MSVCRT rules: backslashes before a quote are doubled, the argument is
// quoted), then every cmd.exe metacharacter with ^ — twice, because the shim passes %* on to the
// program through cmd's parser once more.
func BatchArg(arg string) string {
	// MSVCRT: a run of backslashes before a quote is doubled, then every quote is escaped (two steps,
	// so the quote escaping is a plain ReplaceAll that code scanning recognizes).
	arg = quoteBackslashes.ReplaceAllString(arg, `$1$1"`)
	arg = strings.ReplaceAll(arg, `"`, `\"`)
	arg = trailingSlashes.ReplaceAllString(arg, `$1$1`)
	arg = `"` + arg + `"`
	arg = cmdMeta.ReplaceAllString(arg, `^$1`)
	return cmdMeta.ReplaceAllString(arg, `^$1`)
}

// BatchCommandLine is the whole command line that runs the shim: `"<comspec>" /d /s /c "<program>
// <args>"` (cmd /s strips the outer quotes). The program's own path is quoted, not escaped.
func BatchCommandLine(comspec, program string, args []string) string {
	// A Windows path cannot contain a quote; dropping any keeps a crafted program name (an MCP server's
	// command from the config) from closing the quotes and adding commands to the cmd.exe line.
	parts := []string{`"` + strings.ReplaceAll(program, `"`, "") + `"`}
	for _, arg := range args {
		parts = append(parts, BatchArg(arg))
	}
	return `"` + comspec + `" /d /s /c "` + strings.Join(parts, " ") + `"`
}

// comspec is cmd.exe's path (%ComSpec%).
func comspec() string {
	if c := os.Getenv("ComSpec"); c != "" {
		return c
	}
	return `C:\Windows\System32\cmd.exe`
}

// Command is exec.Command for a program found by Find. A .cmd/.bat shim on Windows is started through
// cmd.exe with a command line built by BatchCommandLine; everything else is exec.Command.
func Command(program string, args ...string) *exec.Cmd {
	return command(nil, program, args...)
}

// CommandContext is Command that is killed when ctx ends (nil ctx: none).
func CommandContext(ctx context.Context, program string, args ...string) *exec.Cmd {
	return command(ctx, program, args...)
}

func command(ctx context.Context, program string, args ...string) *exec.Cmd {
	name, rest := program, args
	var attr *syscall.SysProcAttr
	if runtime.GOOS == "windows" && IsBatch(program) {
		shell := comspec()
		if attr = cmdLineAttr(BatchCommandLine(shell, program, args)); attr != nil {
			name, rest = shell, nil
		}
	}
	var cmd *exec.Cmd
	if ctx == nil {
		cmd = exec.Command(name, rest...)
	} else {
		cmd = exec.CommandContext(ctx, name, rest...)
	}
	cmd.SysProcAttr = attr
	return cmd
}

// Output is what a short program printed.
type Output struct {
	Stdout, Stderr string
	Code           int // exit code, -1 when it could not run or was killed
}

// Run runs a short helper program (systemctl) and waits for it. A program that cannot start gives an
// error; a non-zero exit is no error (see Code).
func Run(ctx context.Context, timeout time.Duration, name string, args ...string) (Output, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = hiddenAttr()
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	out := Output{Stdout: stdout.String(), Stderr: stderr.String(), Code: -1}
	if cmd.ProcessState != nil {
		out.Code = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return out, fmt.Errorf("%s timed out", name)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out, nil
	}
	return out, err
}

// StartDetached starts a program that outlives the caller (the app started from the settings): own
// session/process group, no console, stdio closed.
func StartDetached(program string, args []string, dir string) error {
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = detachedAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
