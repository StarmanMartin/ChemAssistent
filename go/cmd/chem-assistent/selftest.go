package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/documents"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtksource"
)

// Version is the release (the release workflow sets it with -ldflags "-X main.Version=...").
var Version = "dev"

// selfCheck is one line of the self-test report.
type selfCheck struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Ms      int64  `json:"ms"`
}

// selfReport is the self-test's `--json` output.
type selfReport struct {
	Version string      `json:"version"`
	OS      string      `json:"os"`
	Arch    string      `json:"arch"`
	OK      bool        `json:"ok"`
	Checks  []selfCheck `json:"checks"`
}

// selfTest collects the checks. A check function returns the detail and an error (nil = ok);
// errSkipped (wrapped text) marks a skipped one.
type selfTest struct {
	checks []selfCheck
	out    io.Writer
	json   bool
}

type skipError string

func (s skipError) Error() string { return string(s) }

func (t *selfTest) run(name string, fn func() (string, error)) {
	begin := time.Now()
	c := selfCheck{Name: name}
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.Detail, c.OK = fmt.Sprint("panic: ", r), false
			}
		}()
		detail, err := fn()
		var skip skipError
		switch {
		case err == nil:
			c.OK, c.Detail = true, detail
		case errors.As(err, &skip):
			c.OK, c.Skipped, c.Detail = true, true, string(skip)
		default:
			c.Detail = err.Error()
		}
	}()
	c.Ms = time.Since(begin).Milliseconds()
	t.checks = append(t.checks, c)
	if !t.json {
		status := "ok  "
		switch {
		case c.Skipped:
			status = "skip"
		case !c.OK:
			status = "FAIL"
		}
		fmt.Fprintf(t.out, "%s %-18s %5d ms  %s\n", status, c.Name, c.Ms, c.Detail)
	}
}

// platformCheck is a check of one platform (selftest_other.go, selftest_windows.go).
type platformCheck struct {
	name string
	fn   func(real bool) (string, error)
}

// runSelfTest is `chem-assistent self-test [--json] [--no-gtk] [--real-keyring]` and
// `chem-assistent self-test --check-data`. The checks run against throwaway folders and an in-memory
// keyring (the user's config, history and keyring stay untouched; --real-keyring adds a round trip
// through the system keyring with a throwaway key — run it only in a private session). It returns 1
// when a check failed.
func runSelfTest(args []string) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the report as JSON")
	noGTK := fs.Bool("no-gtk", false, "skip the checks that need a display")
	real := fs.Bool("real-keyring", false, "also store, read and delete one throwaway secret in the system keyring")
	data := fs.Bool("check-data", false, "report what the app finds in the user's own config, history and lessons (read only)")
	reportFile := fs.String("report", "", "also write the JSON report to this file (the windowed exe has no console)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *data {
		return checkData(os.Stdout)
	}
	runtime.LockOSThread() // GTK belongs to this thread

	root, err := os.MkdirTemp("", "ca-st")
	if err != nil {
		fmt.Fprintln(os.Stderr, "self-test:", err)
		return 1
	}
	defer os.RemoveAll(root)
	for name, dir := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_RUNTIME_DIR": "run",
		"APPDATA": "appdata", "LOCALAPPDATA": "localappdata"} {
		os.Setenv(name, filepath.Join(root, dir))
	}
	os.MkdirAll(filepath.Join(root, "run"), 0o700)
	for _, name := range []string{config.PasswordEnv, config.AITokenEnv, config.GeminiTokenEnv, "CHEMASSISTENT_WORKSPACE"} {
		os.Unsetenv(name)
	}
	// The config checks always use an in-memory keyring: they save every secret key (empty = delete)
	// and switch use_keyring off (which deletes all of them), so against the system keyring they would
	// wipe the user's real secrets (the items are shared by key, whatever the config folder).
	useMemory := func() func() { return keystore.UseBackend(&memoryKeyring{secrets: map[string]string{}}) }
	restoreKeyring := useMemory()
	defer func() { restoreKeyring() }()
	config.ResetForTest()

	t := &selfTest{out: os.Stdout, json: *asJSON}
	t.run("config+keyring", checkConfigKeyring)
	t.run("save lock", checkSaveLock)
	t.run("ipc", func() (string, error) { return checkIPC(root) })
	t.run("pdfium", func() (string, error) { return checkPDF(root) })
	if *real { // only the throwaway-key checks below see the system keyring
		restoreKeyring()
		restoreKeyring = func() {}
		config.ResetForTest()
	}
	for _, p := range platformChecks() {
		t.run(p.name, func() (string, error) { return p.fn(*real) })
	}
	if *real {
		t.run("system keyring", checkRealKeyring)
		restoreKeyring = useMemory()
		config.ResetForTest()
	}
	if *noGTK {
		t.run("gtk", func() (string, error) { return "", skipError("--no-gtk") })
	} else {
		t.guiChecks()
	}

	report := selfReport{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH, OK: true, Checks: t.checks}
	for _, c := range t.checks {
		report.OK = report.OK && c.OK
	}
	if *reportFile != "" {
		if data, err := json.MarshalIndent(report, "", "  "); err == nil {
			_ = os.WriteFile(*reportFile, append(data, '\n'), 0o600)
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(report)
	} else if report.OK {
		fmt.Printf("self-test ok (%s %s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
	} else {
		fmt.Println("self-test FAILED")
	}
	if !report.OK {
		return 1
	}
	return 0
}

// --- the checks -------------------------------------------------------------------------------

// memoryKeyring is keystore.Backend in memory (the self-test's private keyring).
type memoryKeyring struct {
	mu      sync.Mutex
	secrets map[string]string
}

func (m *memoryKeyring) Name() string { return "memory" }
func (m *memoryKeyring) Read(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.secrets[key], nil
}
func (m *memoryKeyring) ReadAll(keys []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := m.secrets[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (m *memoryKeyring) Write(key, value, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[key] = value
	return nil
}
func (m *memoryKeyring) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, key)
	return nil
}

// checkConfigKeyring saves a config with a secret: the keyring gets it and config.json the marker only;
// with use_keyring off the file keeps it; the order of unknown keys survives.
func checkConfigKeyring() (string, error) {
	store := keystore.Get()
	if store == nil {
		return "", skipError("no keyring: " + keystore.Problem())
	}
	raw := config.ReadRawConfig(config.Options{})
	raw.Set("ai_token", "selftest-secret")
	raw.Set("zz_unknown", "kept")
	if err := config.SaveRawConfig(raw.Map); err != nil {
		return "", err
	}
	text, err := os.ReadFile(paths.ConfigFile())
	if err != nil {
		return "", err
	}
	if bytes.Contains(text, []byte("selftest-secret")) || !bytes.Contains(text, []byte(`"secret_store": "keyring"`)) {
		return "", fmt.Errorf("the secret is in config.json or the marker is missing")
	}
	if got, _ := store.Read("ai_token"); got != "selftest-secret" {
		return "", fmt.Errorf("the keyring does not hold the secret")
	}
	config.ResetForTest()
	again := config.ReadRawConfig(config.Options{})
	if again.Str("ai_token") != "selftest-secret" || again.Str("zz_unknown") != "kept" || again.KeyringProblem != "" {
		return "", fmt.Errorf("read back: token %q, unknown key %q, problem %q", again.Str("ai_token"), again.Str("zz_unknown"), again.KeyringProblem)
	}
	again.Set("use_keyring", false)
	if err := config.SaveRawConfig(again.Map); err != nil {
		return "", err
	}
	text, _ = os.ReadFile(paths.ConfigFile())
	if got, _ := store.Read("ai_token"); !bytes.Contains(text, []byte("selftest-secret")) || got != "" {
		return "", fmt.Errorf("with use_keyring off the secret must be in the file only")
	}
	return "keyring (" + store.Name() + ") and file mode round trip", nil
}

// checkSaveLock saves from several goroutines at once; every save must succeed (they queue on the lock).
func checkSaveLock() (string, error) {
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			raw := config.ReadRawConfig(config.Options{})
			raw.Set("prompt_width", 600+i)
			if err := config.SaveRawConfig(raw.Map); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		return "", err
	}
	if _, err := os.Stat(paths.ConfigFile() + ".lock"); err != nil {
		return "", fmt.Errorf("no lock file: %v", err)
	}
	return "8 concurrent saves", nil
}

type selfHandler struct{ shown chan struct{} }

func (h selfHandler) Show() {
	select {
	case h.shown <- struct{}{}:
	default:
	}
}
func (h selfHandler) Hotkey() {}
func (h selfHandler) Execute(_ context.Context, session, purpose, code, target, tool string) string {
	return "executed " + code
}
func (h selfHandler) MCP(context.Context, string, string) any { return []string{} }

// checkIPC listens on the app's server type, asks it to show and to execute.
func checkIPC(root string) (string, error) {
	cfg := ipc.Config{TCP: paths.Windows, Socket: filepath.Join(root, "run", "ca.sock"), EndpointFile: filepath.Join(root, "endpoint.json")}
	h := selfHandler{shown: make(chan struct{}, 1)}
	srv := ipc.NewServer(cfg, h)
	if err := srv.Listen(); err != nil {
		return "", err
	}
	defer srv.Close()
	if !app.SignalRunning(cfg) {
		return "", fmt.Errorf("a second start finds no running instance")
	}
	select {
	case <-h.shown:
	case <-time.After(3 * time.Second):
		return "", fmt.Errorf("the show request did not arrive")
	}
	address, token := cfg.Endpoint()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := cfg.Call(ctx, ipc.Request{Type: ipc.TypeExecute, Token: token, Session: "s", Code: "1+1"})
	if err != nil {
		return "", err
	}
	if !strings.Contains(string(raw), "executed 1+1") {
		return "", fmt.Errorf("execute answered %s", raw)
	}
	return address, nil
}

// selfPDF is a one-page PDF with the text "Self test PDF".
func selfPDF() []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		"", // the stream
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	stream := "BT /F1 18 Tf 10 40 Td (Self test PDF) Tj ET"
	objects[3] = fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream)
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

// checkPDF reads and renders a PDF with the built-in pdfium (WebAssembly; the compile cache goes to the state dir).
func checkPDF(root string) (string, error) {
	file := filepath.Join(root, "self.pdf")
	if err := os.WriteFile(file, selfPDF(), 0o600); err != nil {
		return "", err
	}
	defer documents.Close()
	pages, err := documents.PageCount(file)
	if err != nil || pages != 1 {
		return "", fmt.Errorf("pages %d: %v", pages, err)
	}
	text, _, err := documents.PDFText(file)
	if err != nil || len(text) != 1 || !strings.Contains(text[0], "Self test PDF") {
		return "", fmt.Errorf("text %q: %v", text, err)
	}
	img, err := documents.RenderPage(file, 1, "full")
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(img.Data, []byte("\x89PNG")) || img.Width < 10 {
		return "", fmt.Errorf("no PNG (%d bytes, %dx%d)", len(img.Data), img.Width, img.Height)
	}
	return fmt.Sprintf("text and a %dx%d PNG, start %d ms", img.Width, img.Height, documents.StartTime().Milliseconds()), nil
}

// checkRealKeyring (--real-keyring: no in-memory keyring is installed) stores, reads and deletes one throwaway secret in the real keyring (--real-keyring).
func checkRealKeyring() (string, error) {
	b := keystore.Get()
	if b == nil {
		return "", skipError("no system keyring: " + keystore.Problem())
	}
	raw := make([]byte, 6)
	rand.Read(raw)
	key := "selftest-" + hex.EncodeToString(raw)
	if err := b.Write(key, "value-1", "ChemAssistent self-test"); err != nil {
		return "", err
	}
	defer b.Delete(key)
	got, err := b.Read(key)
	if err != nil || got != "value-1" {
		return "", fmt.Errorf("read back %q: %v", got, err)
	}
	if err := b.Delete(key); err != nil {
		return "", err
	}
	if got, _ := b.Read(key); got != "" {
		return "", fmt.Errorf("the secret is still there")
	}
	return b.Name(), nil
}

// --- GTK --------------------------------------------------------------------------------------

// guiChecks run the checks that need a display (an Xvfb in the container).
func (t *selfTest) guiChecks() {
	ok := false
	t.run("gtk", func() (string, error) {
		if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return "", fmt.Errorf("no display (DISPLAY is empty; run under xvfb-run or use --no-gtk)")
		}
		forceX11()
		if err := gtk.InitCheck(nil); err != nil {
			return "", err
		}
		if err := ui.ApplyTheme(); err != nil {
			return "", fmt.Errorf("theme: %v", err)
		}
		win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
		if err != nil {
			return "", err
		}
		label, _ := gtk.LabelNew("ChemAssistent self-test")
		win.Add(label)
		win.ShowAll()
		pumpGTK(150 * time.Millisecond)
		mapped := win.GetVisible()
		win.Destroy()
		if !mapped {
			return "", fmt.Errorf("the window did not show")
		}
		ok = true
		major, minor := gtk.GetMajorVersion(), gtk.GetMinorVersion()
		return fmt.Sprintf("GTK %d.%d, window shown", major, minor), nil
	})
	if !ok {
		return
	}
	t.run("icons (svg)", func() (string, error) {
		for _, fn := range []func(int) ([]byte, error){ui.PanelIconPNG, ui.AppIconPNG} {
			png, err := fn(48)
			if err != nil {
				return "", err
			}
			if !bytes.HasPrefix(png, []byte("\x89PNG")) {
				return "", fmt.Errorf("no PNG from the SVG (%d bytes)", len(png))
			}
		}
		return "librsvg renders the app icons", nil
	})
	t.run("sourceview", func() (string, error) {
		buf := gtksource.NewBuffer()
		view := gtksource.NewView(buf)
		if view == nil {
			return "", fmt.Errorf("no view")
		}
		langs := gtksource.Languages()
		have := false
		for _, l := range langs {
			have = have || l == "python3" || l == "python"
		}
		if !have {
			return "", fmt.Errorf("no Python language spec among %d languages", len(langs))
		}
		return fmt.Sprintf("%d languages, %d style schemes", len(langs), len(gtksource.StyleSchemes())), nil
	})
	t.run("settings window", func() (string, error) {
		w, err := ui.NewSettingsWindow(ui.SettingsOptions{})
		if err != nil {
			return "", err
		}
		w.Show()
		pumpGTK(300 * time.Millisecond)
		visible := w.GtkWindow().GetVisible()
		w.GtkWindow().Destroy()
		pumpGTK(50 * time.Millisecond)
		if !visible {
			return "", fmt.Errorf("the settings window did not show")
		}
		return "built and shown", nil
	})
}

// pumpGTK runs the main loop's pending events for d.
func pumpGTK(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --- --check-data -----------------------------------------------------------------------------

// checkData prints, as JSON and read only, what this version of the app finds in the user's own data:
// the other app (Python or Go) wrote it. Secrets appear only as booleans and the SHA-256 of ai_token.
func checkData(out io.Writer) int {
	raw := config.ReadRawConfig(config.Options{})
	secrets := map[string]bool{}
	for _, key := range config.SecretKeys {
		secrets[key] = raw.Str(key) != ""
	}
	sum := sha256.Sum256([]byte(raw.Str("ai_token")))
	ids := append([]string{}, history.SavedIDs()...) // read only: Entries would convert old JSON files
	_, entries := lessons.Parse(lessons.ReadText())
	keys := []string{}
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	report := map[string]any{
		"config_file":      paths.ConfigFile(),
		"config_keys":      raw.Keys(),
		"secrets":          secrets,
		"ai_token_sha256":  hex.EncodeToString(sum[:]),
		"keyring_problem":  raw.KeyringProblem,
		"secret_store":     raw.Str(config.SecretStoreKey),
		"url":              raw.Str("url"),
		"ai_url":           raw.Str("ai_url"),
		"ai_model":         raw.Str("ai_model"),
		"conversation_ids": ids,
		"lesson_keys":      keys,
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.Encode(report)
	return 0
}
