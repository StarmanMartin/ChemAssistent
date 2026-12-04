package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// Ports of the file-tool tests of tests/test_agent.py that are not covered by the compat fixtures.

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newSandbox(t *testing.T) (*Sandbox, string, string) {
	t.Helper()
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	skills := filepath.Join(root, "skills")
	for _, dir := range []string{ws, skills} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Sandbox{Workspace: ws, SkillsDir: skills, Roots: BaseRoots(false, ws, "")}, ws, skills
}

func TestReadFileLimitsAndBinary(t *testing.T) {
	s, ws, _ := newSandbox(t)
	var lines []string
	for n := 1; n <= 50; n++ {
		lines = append(lines, "line "+strings.Repeat("x", n%3))
	}
	write(t, filepath.Join(ws, "long.txt"), strings.Join(lines, "\n"))
	text, err := s.ReadFile("long.txt", 1, 10)
	if err != nil || !strings.Contains(text, "lines 1-10 of 50") || !strings.Contains(text, "read_file with offset 11") {
		t.Fatalf("%q %v", text, err)
	}
	write(t, filepath.Join(ws, "image.png"), "\x89PNG\x00\x00binary")
	if text, _ := s.ReadFile("image.png", 0, 0); !strings.Contains(text, "binary file") {
		t.Error(text)
	}
	if _, err := s.ReadFile("nope.txt", 0, 0); err == nil || err.Error() != "nope.txt does not exist." {
		t.Error(err)
	}
}

func TestSkillReferencesResolveRelativeToTheSkill(t *testing.T) {
	s, ws, skills := newSandbox(t)
	apiSkill := filepath.Join(ws, "chemotionapi", "skills", "chemotion-api")
	write(t, filepath.Join(apiSkill, "SKILL.md"), "---\nname: chemotion-api\n---\nRead `references/api.md`.\n")
	write(t, filepath.Join(apiSkill, "references", "api.md"), "Sample.save()\n")
	jupyter := filepath.Join(skills, "jupyter-calculations")
	write(t, filepath.Join(jupyter, "SKILL.md"), "---\nname: jupyter-calculations\n---\n")
	write(t, filepath.Join(jupyter, "references", "xtb.md"), "GFN2-xTB\n")

	if text, err := s.ReadFile("references/api.md", 0, 0); err != nil || !strings.Contains(text, "Sample.save()") {
		t.Fatal(text, err)
	}
	if text, _ := s.ListFiles("references"); !strings.Contains(text, "api.md") {
		t.Error(text)
	}
	// The app's skills only with SkillsDir among the roots (JupyterLab on).
	if _, err := s.ReadFile("references/xtb.md", 0, 0); err == nil {
		t.Error("xtb.md readable without the skills root")
	}
	s.AddRoot(skills)
	if text, err := s.ReadFile("references/xtb.md", 0, 0); err != nil || !strings.Contains(text, "GFN2-xTB") {
		t.Fatal(text, err)
	}
	// Workspace paths win; the same name in two skills is ambiguous; no escape.
	write(t, filepath.Join(ws, "references", "api.md"), "workspace copy\n")
	if text, _ := s.ReadFile("references/api.md", 0, 0); !strings.Contains(text, "workspace copy") {
		t.Error(text)
	}
	write(t, filepath.Join(jupyter, "references", "setup.md"), "a\n")
	write(t, filepath.Join(apiSkill, "references", "setup.md"), "b\n")
	if _, err := s.ReadFile("references/setup.md", 0, 0); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Error(err)
	}
	write(t, filepath.Join(filepath.Dir(skills), "secret.txt"), "no\n")
	if _, err := s.ReadFile("../../secret.txt", 0, 0); err == nil {
		t.Error("escaped the workspace")
	}
}

func TestPDFsThroughTheFileTools(t *testing.T) {
	s, ws, _ := newSandbox(t)
	fixture, err := os.ReadFile(filepath.Join(agentDir, "attachments", "papers", "a.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	paper := filepath.Join(dir, "paper.pdf")
	write(t, paper, string(fixture))
	write(t, filepath.Join(dir, "broken.pdf"), "%PDF-1.4 nothing")
	write(t, filepath.Join(dir, "notes.txt"), "see Scheme 2\n")
	s.AddRoot(dir)
	real, _ := filepath.EvalSymlinks(paper)

	text, err := s.ReadFile(paper, 0, 0)
	if err != nil || !strings.Contains(text, real+", lines 1-5 of 5:") || !strings.Contains(text, "     1\t--- page 1 of 2 ---") {
		t.Fatal(text, err)
	}
	if page, _ := s.ReadFile(paper, 3, 2); !strings.Contains(page, "lines 3-4 of 5") || !strings.Contains(page, "read_file with offset 5") {
		t.Error(page)
	}
	if _, err := s.ReadFile(filepath.Join(dir, "broken.pdf"), 0, 0); err == nil || !strings.Contains(err.Error(), "cannot be read as a PDF") {
		t.Error(err)
	}

	found, err := s.Grep("scheme", dir, "")
	if err != nil || !strings.Contains(found, real+":5 (page 2): Scheme on page two") ||
		!strings.Contains(found, filepath.Join(filepath.Dir(real), "notes.txt")+":1: see Scheme 2") {
		t.Fatal(found, err)
	}
	// Page markers themselves are no matches.
	if marker, _ := s.Grep("page", paper, ""); strings.Contains(strings.ReplaceAll(marker, "No matches.", ""), "--- page") {
		t.Error(marker)
	}
	_ = ws
}

func TestViewPage(t *testing.T) {
	s, _, _ := newSandbox(t)
	fixture, _ := os.ReadFile(filepath.Join(agentDir, "attachments", "paper.pdf"))
	dir := t.TempDir()
	write(t, filepath.Join(dir, "paper.pdf"), string(fixture))
	png, _ := os.ReadFile(filepath.Join(agentDir, "attachments", "image.png"))
	write(t, filepath.Join(dir, "scheme.png"), string(png))
	write(t, filepath.Join(dir, "notes.txt"), "text")
	s.AddRoot(dir)
	paper := filepath.Join(dir, "paper.pdf")
	real, _ := filepath.EvalSymlinks(paper)

	text, image, target, err := s.ViewPage(paper, 2, "top")
	if err != nil || !strings.HasPrefix(text, "Page 2 of 3 of "+real+" (") || !strings.Contains(text, ", top); the image follows") ||
		image.Mime != "image/png" || target != real {
		t.Fatal(text, err)
	}
	text, image, _, err = s.ViewPage(filepath.Join(dir, "scheme.png"), nil, nil)
	if err != nil || !strings.Contains(text, " (4×3 px)") || string(image.Data) != string(png) {
		t.Fatal(text, err)
	}
	for path, want := range map[string]string{paper: "give the page", filepath.Join(dir, "notes.txt"): "neither a PDF nor a picture",
		outsideFile(t): "outside the workspace"} {
		if _, _, _, err := s.ViewPage(path, nil, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	if _, _, _, err := s.ViewPage(paper, 9, nil); err == nil || !strings.Contains(err.Error(), "page 9 does not exist") {
		t.Error(err)
	}
}

func TestDescribeAttachment(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), strings.Repeat("x", 2048))
	if got := DescribeAttachment(filepath.Join(dir, "a.txt")); !strings.Contains(got, "text file, 2.0 kB") {
		t.Error(got)
	}
	if got := DescribeAttachment(dir); !strings.Contains(got, "folder, 1 files") || !strings.HasPrefix(got, "- "+dir+string(filepath.Separator)) {
		t.Error(got)
	}
}

func TestCallUnknownToolIsNotHandled(t *testing.T) {
	s, _, _ := newSandbox(t)
	if s.Call("execute_python", map[string]any{}).Handled {
		t.Error("handled")
	}
}

func TestPythonHelpers(t *testing.T) {
	if got := pySplitlines("a\r\nb\rc\n\nd\x0be f"); strings.Join(got, "|") != "a|b|c||d|e|f" {
		t.Errorf("%q", got)
	}
	if got := pySplitlines("a\n"); len(got) != 1 {
		t.Errorf("%q", got)
	}
	if got := decodeReplace([]byte("a\xe2\x82b\xffc")); got != "a�b�c" {
		t.Errorf("%q", got)
	}
	for f, want := range map[float64]string{1: "1.0", 1e3: "1000.0", 1e16: "1e+16", 1e-7: "1e-07", 0.1: "0.1", 123456789012345680: "1.2345678901234568e+17", 2.5: "2.5", -0.0001: "-0.0001"} {
		if got := pyfmt.FloatRepr(f); got != want {
			t.Errorf("repr(%v) = %s, want %s", f, got, want)
		}
	}
	if n, err := pyInt("  12 "); err != nil || n != 12 {
		t.Error(n, err)
	}
	if _, err := pyInt("1.5"); err == nil || err.Error() != "invalid literal for int() with base 10: '1.5'" {
		t.Error(err)
	}
	if got := ToolSummary("list_files", map[string]any{}); got != "Listed the workspace" {
		t.Error(got)
	}
}

func TestIndentJSONKeepsTheModelsKeyOrder(t *testing.T) {
	got := IndentJSON(`{"z": 1, "a": {"y": [1, 2], "b": "ü"}}`)
	want := "{\n  \"z\": 1,\n  \"a\": {\n    \"y\": [\n      1,\n      2\n    ],\n    \"b\": \"ü\"\n  }\n}"
	if got != want {
		t.Errorf("%q", got)
	}
}

func TestDelegateTaskTool(t *testing.T) {
	names := func(o Options) []string {
		var out []string
		for _, tool := range BuildTools(o) {
			out = append(out, ToolName(tool))
		}
		return out
	}
	off := names(Options{Mode: "off", Jupyter: true, Vision: true})
	for _, n := range off {
		if n == "delegate_task" {
			t.Fatal("delegate_task is off by default")
		}
	}
	on := names(Options{Mode: "off", Jupyter: true, Vision: true, Subagents: true})
	// after the execute/job tools, before the file tools
	want := []string{"execute_python", "execute_jupyter", "start_jupyter_job", "jupyter_jobs", "delegate_task", "read_file"}
	if !reflect.DeepEqual(on[:6], want) {
		t.Fatalf("order %v", on)
	}
	child := names(Options{Mode: "off", Jupyter: true, Vision: true, Subagents: true, Subagent: true})
	if !reflect.DeepEqual(child, off[:len(off)-1]) { // minus save_lesson
		t.Fatalf("child %v, main without delegate %v", child, off)
	}
	tool := DelegateTaskTool()["function"].(obj)["parameters"].(obj)
	if !reflect.DeepEqual(tool["required"], []string{"task"}) {
		t.Fatalf("required %v", tool["required"])
	}
}
