package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/documents"
)

// The fixtures are written by go/testdata/compat/make_agent.py from Python's
// agent.py; see its docstring for the placeholder @AGENT@.

const placeholder = "@AGENT@"

var agentDir string // go/testdata/compat/agent, resolved

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tools-test-")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		os.Setenv(name, dir)
	}
	abs, err := filepath.Abs(filepath.Join("..", "..", "testdata", "compat", "agent"))
	if err != nil {
		panic(err)
	}
	agentDir, err = filepath.EvalSymlinks(abs)
	if err != nil {
		panic(err)
	}
	code := m.Run()
	documents.Close()
	os.RemoveAll(dir)
	os.Exit(code)
}

func expand(s string) string { return strings.ReplaceAll(s, placeholder, filepath.ToSlash(agentDir)) }

func expandDeep(v any) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, placeholder, agentDir)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = expandDeep(item)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = expandDeep(item)
		}
		return out
	}
	return v
}

// norm is what Python's norm() did: the directory becomes the placeholder.
func norm(s string) string {
	s = strings.ReplaceAll(s, agentDir, placeholder)
	if runtime.GOOS == "windows" {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	return s
}

func loadJSON(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(agentDir, name))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		t.Fatal(name, err)
	}
}

// dumps is json.dumps(sort_keys=True, separators=(",", ":"), ensure_ascii=False).
func dumps(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func shaOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type toolsFixture struct {
	Specs map[string]string `json:"specs"`
	Cases []struct {
		Mode      string   `json:"mode"`
		Jupyter   bool     `json:"jupyter"`
		Developer bool     `json:"developer"`
		Headless  bool     `json:"headless"`
		Vision    bool     `json:"vision"`
		Tools     []string `json:"tools"`
		Names     []string `json:"names"`
	} `json:"cases"`
	Singles []struct {
		Kind     string `json:"kind"`
		Mode     string `json:"mode"`
		Headless bool   `json:"headless"`
		Index    int    `json:"index"`
		SHA      string `json:"sha"`
	} `json:"singles"`
}

func checkSpec(t *testing.T, label string, fx *toolsFixture, tool Tool, sha string) {
	t.Helper()
	got := dumps(t, tool)
	// The one deliberate difference: grep names its RE2 syntax (GrepSyntax).
	got = strings.Replace(got, "("+GrepSyntax+",", "("+PythonGrepSyntax+",", 1)
	if shaOf(got) != sha {
		t.Errorf("%s differs from Python:\n got: %s\nwant: %s", label, got, fx.Specs[sha])
	}
}

// TestCompatToolSpecs: G10 changed tools.json on purpose (shas and specs regenerated from the Go
// output): the tool descriptions say the user confirms the code "in the conversation" instead of "in
// the result panel", which no longer exists.
func TestCompatToolSpecs(t *testing.T) {
	var fx toolsFixture
	loadJSON(t, "tools.json", &fx)
	for _, s := range fx.Singles {
		var tool Tool
		switch s.Kind {
		case "execute_python":
			tool = ExecutePythonTool(s.Mode, s.Headless)
		case "execute_jupyter":
			tool = ExecuteJupyterTool(s.Mode, s.Headless)
		case "start_jupyter_job":
			tool = StartJupyterJobTool(s.Mode)
		case "jupyter_jobs":
			tool = JupyterJobsTool()
		case "save_lesson":
			tool = SaveLessonTool()
		case "report_api_bug":
			tool = ReportAPIBugTool()
		case "view_page":
			tool = ViewPageTool()
		case "read_only":
			tool = ReadOnlyTools()[s.Index]
		case "mcp_admin":
			tool = MCPAdminTools()[s.Index]
		default:
			t.Fatal("unknown kind", s.Kind)
		}
		checkSpec(t, s.Kind+"/"+s.Mode, &fx, tool, s.SHA)
	}
	t.Logf("%d single tool specs", len(fx.Singles))
}

func TestCompatBuildTools(t *testing.T) {
	var fx toolsFixture
	loadJSON(t, "tools.json", &fx)
	for _, c := range fx.Cases {
		list := BuildTools(Options{Mode: c.Mode, Jupyter: c.Jupyter, Developer: c.Developer, Headless: c.Headless, Vision: c.Vision})
		label := strings.Join([]string{c.Mode, boolStr("jupyter", c.Jupyter), boolStr("developer", c.Developer),
			boolStr("headless", c.Headless), boolStr("vision", c.Vision)}, "/")
		if len(list) != len(c.Tools) {
			t.Errorf("%s: %d tools, want %d (%v)", label, len(list), len(c.Tools), c.Names)
			continue
		}
		for i, tool := range list {
			if ToolName(tool) != c.Names[i] {
				t.Errorf("%s: tool %d is %s, want %s", label, i, ToolName(tool), c.Names[i])
			}
			checkSpec(t, label+"/"+c.Names[i], &fx, tool, c.Tools[i])
		}
	}
	t.Logf("%d build_tools combinations", len(fx.Cases))
}

func boolStr(name string, v bool) string {
	if v {
		return name
	}
	return "no-" + name
}

type fileCase struct {
	Tool       string         `json:"tool"`
	Roots      string         `json:"roots"`
	Args       map[string]any `json:"args"`
	Text       string         `json:"text"`
	PrefixOnly string         `json:"prefix_only"`
	Image      *struct {
		Mime   string      `json:"mime"`
		Width  json.Number `json:"width"`
		Height json.Number `json:"height"`
		Path   string      `json:"path"`
	} `json:"image"`
}

func sandboxFor(name string) *Sandbox {
	ws := filepath.Join(agentDir, "workspace")
	s := &Sandbox{Workspace: ws, SkillsDir: filepath.Join(agentDir, "skills")}
	att := filepath.Join(agentDir, "attachments")
	switch name {
	case "base":
		s.Roots = BaseRoots(false, ws, "")
	case "history":
		s.Roots = BaseRoots(true, ws, filepath.Join(agentDir, "history"))
	case "attach":
		s.Roots = BaseRoots(false, ws, "")
		s.AddRoot(att)
	case "files":
		s.Roots = BaseRoots(false, ws, "")
		for _, f := range []string{"paper.pdf", "papers", "notes.txt", "data.bin", "image.png"} {
			s.AddRoot(filepath.Join(att, f))
		}
	case "jupyter":
		s.Roots = BaseRoots(false, ws, "")
		s.AddRoot(filepath.Join(agentDir, "exchange", "conv-1"))
		s.AddRoot(s.SkillsDir)
	default:
		panic(name)
	}
	return s
}

func TestCompatFileTools(t *testing.T) {
	var fx struct {
		Cases []fileCase `json:"cases"`
	}
	loadJSON(t, "filetools.json", &fx)
	errors := 0
	for i, c := range fx.Cases {
		if runtime.GOOS == "windows" && strings.Contains(dumps(t, c.Args), `"/etc`) {
			// Recorded on Linux: /etc/... is absolute there, workspace-relative on
			// Windows (no drive; Python's is_absolute() says the same).
			continue
		}
		args := expandDeep(c.Args).(map[string]any)
		got := sandboxFor(c.Roots).Call(c.Tool, args)
		if !got.Handled {
			t.Fatalf("case %d: %s not handled", i, c.Tool)
		}
		text := norm(got.Text)
		label := c.Tool + " " + c.Roots + " " + dumps(t, c.Args)
		if strings.HasPrefix(c.Text, "Error") {
			errors++
		}
		if c.PrefixOnly != "" {
			if !strings.HasPrefix(text, c.PrefixOnly) {
				t.Errorf("%s:\n got: %q\nwant prefix: %q", label, text, c.PrefixOnly)
			}
			continue
		}
		if text != c.Text {
			t.Errorf("%s:\n got: %q\nwant: %q", label, text, c.Text)
		}
		if c.Image != nil {
			if got.Image == nil {
				t.Errorf("%s: no image", label)
				continue
			}
			if got.Image.Mime != c.Image.Mime || got.Image.Width != atoi(c.Image.Width) || got.Image.Height != atoi(c.Image.Height) ||
				norm(got.Path) != c.Image.Path {
				t.Errorf("%s: image %s %dx%d %s, want %+v", label, got.Image.Mime, got.Image.Width, got.Image.Height, norm(got.Path), *c.Image)
			}
			if len(got.Image.Data) < 8 || string(got.Image.Data[1:4]) != "PNG" && c.Image.Mime == "image/png" {
				t.Errorf("%s: not a PNG", label)
			}
		} else if got.Image != nil {
			t.Errorf("%s: unexpected image", label)
		}
	}
	t.Logf("%d file tool cases (%d answer with an error)", len(fx.Cases), errors)
}

func atoi(n json.Number) int {
	v, _ := n.Int64()
	return int(v)
}

func TestCompatMisc(t *testing.T) {
	var fx struct {
		Summary []struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
			Text string         `json:"text"`
		} `json:"summary"`
		Clip []struct {
			Text   *string `json:"text"`
			Repeat []any   `json:"repeat"`
			Limit  *int    `json:"limit"`
			Out    string  `json:"out"`
		} `json:"clip"`
		MCPCommand []struct {
			Text string `json:"text"`
			Out  bool   `json:"out"`
		} `json:"mcp_command"`
		MCPEntry []struct {
			Raw   string `json:"raw"`
			Out   string `json:"out"`
			MapOK bool   `json:"map_ok"`
		} `json:"mcp_entry"`
		Indent []struct {
			Raw string `json:"raw"`
			Out string `json:"out"`
		} `json:"indent"`
		Attachments []struct {
			Path string `json:"path"`
			Out  string `json:"out"`
		} `json:"attachments"`
		Constants map[string]any `json:"constants"`
	}
	loadJSON(t, "misc.json", &fx)
	for _, c := range fx.Summary {
		if got := ToolSummary(c.Name, c.Args); got != c.Text {
			t.Errorf("ToolSummary(%s, %v) = %q, want %q", c.Name, c.Args, got, c.Text)
		}
	}
	for _, c := range fx.Clip {
		text := ""
		if c.Text != nil {
			text = *c.Text
		} else {
			text = strings.Repeat(c.Repeat[0].(string), atoi(c.Repeat[1].(json.Number)))
		}
		got := Clip(text)
		if c.Limit != nil {
			got = ClipTo(text, *c.Limit)
		}
		if got != c.Out {
			t.Errorf("clip(%.20q, %v) = %q, want %q", text, c.Limit, got, c.Out)
		}
	}
	for _, c := range fx.MCPCommand {
		if got := MCPCommand(c.Text); got != c.Out {
			t.Errorf("MCPCommand(%q) = %v, want %v", c.Text, got, c.Out)
		}
	}
	for _, c := range fx.MCPEntry {
		if got := MCPServerEntryJSON(c.Raw); got != c.Out {
			t.Errorf("MCPServerEntryJSON(%s):\n got: %s\nwant: %s", c.Raw, got, c.Out)
		}
		if c.MapOK {
			var args map[string]any
			dec := json.NewDecoder(strings.NewReader(c.Raw))
			dec.UseNumber()
			if err := dec.Decode(&args); err != nil {
				t.Fatal(err)
			}
			if got := MCPServerEntry(args); got != c.Out {
				t.Errorf("MCPServerEntry(%s):\n got: %s\nwant: %s", c.Raw, got, c.Out)
			}
		}
	}
	for _, c := range fx.Indent {
		if got := IndentJSON(c.Raw); got != c.Out {
			t.Errorf("IndentJSON(%s):\n got: %s\nwant: %s", c.Raw, got, c.Out)
		}
	}
	for _, c := range fx.Attachments {
		path := strings.ReplaceAll(c.Path, placeholder, agentDir)
		if got := norm(DescribeAttachment(path)); got != c.Out {
			t.Errorf("DescribeAttachment(%s) = %q, want %q", c.Path, got, c.Out)
		}
	}
	consts := map[string]string{
		"ATTACHMENT_NOTE": AttachmentNote, "STOPPED_NOTE": StoppedNote, "RAN_TEXT": RanText, "FAILED_TEXT": FailedText,
		"LESSON_REMINDER": LessonReminder, "IMAGES_NOTE": ImagesNote,
	}
	for name, got := range consts {
		if want, _ := fx.Constants[name].(string); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	numbers := map[string]int{
		"MAX_ANSWER_CHARS": MaxAnswerChars, "MAX_ROUNDS": MaxRounds, "MAX_READ_LINES": MaxReadLines, "MAX_TOOL_CHARS": MaxToolChars,
		"MAX_GREP_MATCHES": MaxGrepMatches, "MAX_LIST_ENTRIES": MaxListEntries, "MAX_GREP_FILES": MaxGrepFiles,
		"MAX_GREP_PDFS": MaxGrepPDFs, "MAX_INLINE_IMAGES": MaxInlineImages,
	}
	for name, got := range numbers {
		if want := atoi(fx.Constants[name].(json.Number)); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	t.Logf("misc: %d summaries, %d clips, %d mcp_command, %d entries, %d indents, %d attachments",
		len(fx.Summary), len(fx.Clip), len(fx.MCPCommand), len(fx.MCPEntry), len(fx.Indent), len(fx.Attachments))
}
