package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/documents"
)

// Error is agent.AgentError: a problem the model is told about ("Error: ...").
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errorf(format string, args ...any) error { return &Error{Msg: fmt.Sprintf(format, args...)} }

// SkipDirs are never listed or searched.
var SkipDirs = map[string]bool{".git": true, "__pycache__": true, ".venv": true, "node_modules": true}

// ChemotionAPISkills is where chemotionapi's skills sit in a workspace.
var chemotionAPISkills = filepath.Join("chemotionapi", "skills")

// Sandbox is what the read-only tools may read: the workspace, the saved
// conversations (history access), the exchange folder and the app's skills
// (JupyterLab), and every attachment. Python passes `roots`, `workspace` and
// the global SKILLS_DIR around; here they are one value, never a global.
type Sandbox struct {
	// Workspace is the conversation's workspace (CHEMOTION_API.md, chemotionapi/).
	Workspace string
	// SkillsDir is the app's own skills folder (config.SKILLS_DIR); "" = none.
	SkillsDir string
	// Roots are the allowed roots (resolved paths), Workspace first (BaseRoots).
	Roots []string
}

// BaseRoots is agent.base_roots: what every conversation may read before any
// attachment: the workspace and, with history access, the saved conversations.
func BaseRoots(historyAccess bool, workspace, historyDir string) []string {
	roots := []string{resolvePath(workspace)}
	if historyAccess {
		roots = append(roots, resolvePath(historyDir))
	}
	return roots
}

// NewSandbox starts from BaseRoots.
func NewSandbox(workspace, skillsDir string, historyAccess bool, historyDir string) *Sandbox {
	return &Sandbox{Workspace: workspace, SkillsDir: skillsDir, Roots: BaseRoots(historyAccess, workspace, historyDir)}
}

// AddRoot makes a path readable (the exchange folder, SkillsDir with
// JupyterLab, an attachment): resolved, once.
func (s *Sandbox) AddRoot(path string) {
	path = resolvePath(path)
	for _, root := range s.Roots {
		if root == path {
			return
		}
	}
	s.Roots = append(s.Roots, path)
}

// resolvePath is Path.resolve(): absolute, symlinks followed as far as the
// path exists, the rest appended.
func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	cur := abs
	var rest []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
	if real, err := filepath.EvalSymlinks(cur); err == nil {
		cur = real
	}
	return filepath.Join(append([]string{cur}, rest...)...)
}

func expandUser(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func within(target, root string) bool {
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (s *Sandbox) allowed(target string) bool {
	for _, root := range s.Roots {
		if within(target, root) {
			return true
		}
	}
	return false
}

func (s *Sandbox) workspace() string { return resolvePath(s.Workspace) }

// skillDirs are the folders of the skills the prompt lists (chemotionapi's in
// the workspace, the app's in SkillsDir) that the roots allow.
func (s *Sandbox) skillDirs() []string {
	var found []string
	for _, base := range []string{filepath.Join(s.workspace(), chemotionAPISkills), s.SkillsDir} {
		if base == "" {
			continue
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(base, name, "SKILL.md")); err == nil {
				found = append(found, filepath.Join(base, name))
			}
		}
	}
	var dirs []string
	for _, dir := range found {
		if dir = resolvePath(dir); s.allowed(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// resolve is agent._resolve: an absolute path inside one of the roots, or a path
// relative to the workspace; a relative path that is not in the workspace may be
// relative to a skill's folder (a SKILL.md points to `references/api.md`).
func (s *Sandbox) resolve(path string) (string, error) {
	if path == "" {
		path = "."
	}
	text := pyStrip(path)
	user := expandUser(text)
	absolute := filepath.IsAbs(user)
	var target string
	if absolute && s.allowed(resolvePath(user)) {
		target = resolvePath(user)
	} else {
		// Relative paths, and "/CHEMOTION_API.md"-style ones, are workspace paths.
		target = resolvePath(filepath.Join(s.workspace(), strings.TrimLeft(text, `/\`)))
		if !absolute && !exists(target) {
			var inSkills []string
			for _, skill := range s.skillDirs() {
				if found := resolvePath(filepath.Join(skill, text)); exists(found) && s.allowed(found) {
					inSkills = append(inSkills, found)
				}
			}
			if len(inSkills) > 1 {
				shown := make([]string, len(inSkills))
				for i, found := range inSkills {
					shown[i] = s.shown(found)
				}
				return "", errorf("%s is ambiguous: %s", path, strings.Join(shown, ", "))
			}
			if len(inSkills) == 1 {
				return inSkills[0], nil
			}
		}
		if !s.allowed(target) || (absolute && !exists(target)) {
			return "", errorf("%s is outside the workspace and the user's attachments.", path)
		}
	}
	if !exists(target) {
		return "", errorf("%s does not exist.", path)
	}
	return target, nil
}

// shown is how a path is named in answers: workspace files relative, others absolute.
func (s *Sandbox) shown(path string) string {
	ws := s.workspace()
	if within(path, ws) {
		rel, _ := filepath.Rel(ws, path)
		return filepath.ToSlash(rel)
	}
	return path
}

func isBinary(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	buf := make([]byte, 8192)
	n, _ := file.Read(buf)
	for _, b := range buf[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}

// osError words an OS error the way Python's OSError prints, for the common cases.
func osError(err error, path string) error {
	var errno syscall.Errno
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errorf("[Errno 2] No such file or directory: %s", pyQuote(path))
	case errors.Is(err, fs.ErrPermission):
		return errorf("[Errno 13] Permission denied: %s", pyQuote(path))
	case errors.As(err, &errno):
		return errorf("[Errno %d] %s: %s", int(errno), errno.Error(), pyQuote(path))
	}
	return err
}

func pdfLines(path string) ([]string, error) {
	lines, err := documents.PDFLines(path)
	if err != nil {
		var doc *documents.DocumentError
		if errors.As(err, &doc) {
			return nil, &Error{Msg: doc.Msg}
		}
		return nil, err
	}
	return lines, nil
}

// ReadFile is agent.read_file: a text file with line numbers, at most
// MaxReadLines lines from `offset` (1-based; 0 means 1); a PDF as its text, each
// page after a "--- page n of m ---" line; a binary file only described.
// limit 0 means MaxReadLines.
func (s *Sandbox) ReadFile(path string, offset, limit int) (string, error) {
	target, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	if isDir(target) {
		return "", errorf("%s is a directory; use list_files.", path)
	}
	var lines []string
	switch {
	case documents.IsPDF(target):
		if lines, err = pdfLines(target); err != nil {
			return "", err
		}
	case isBinary(target):
		info, err := os.Stat(target)
		if err != nil {
			return "", osError(err, target)
		}
		return fmt.Sprintf("%s is a binary file (%d bytes). It cannot be shown as text; execute_python code can open it by its absolute path %s.",
			s.shown(target), info.Size(), target), nil
	default:
		data, err := os.ReadFile(target)
		if err != nil {
			return "", osError(err, target)
		}
		lines = pySplitlines(universalNewlines(decodeReplace(data)))
	}
	if offset == 0 {
		offset = 1
	}
	start := max(1, offset)
	if limit == 0 {
		limit = MaxReadLines
	}
	count := max(1, min(limit, MaxReadLines))
	var chunk []string
	for number := start; number < start+count && number <= len(lines); number++ {
		chunk = append(chunk, fmt.Sprintf("%6d\t%s", number, lines[number-1]))
	}
	text := runePrefix(strings.Join(chunk, "\n"), MaxToolChars)
	end := start + len(chunk) - 1
	more := ""
	if end < len(lines) {
		more = fmt.Sprintf("\n... lines %d-%d not shown (read_file with offset %d)", end+1, len(lines), end+1)
	}
	return fmt.Sprintf("%s, lines %d-%d of %d:\n%s%s", s.shown(target), start, end, len(lines), text, more), nil
}

// fnmatchRegexp translates one glob segment like Python's fnmatch.translate.
func fnmatchRegexp(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString(`(?s)^`)
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch c {
		case '*':
			b.WriteString(`.*`)
		case '?':
			b.WriteString(`.`)
		case '[':
			j := i + 1
			if j < len(runes) && runes[j] == '!' {
				j++
			}
			if j < len(runes) && runes[j] == ']' {
				j++
			}
			for j < len(runes) && runes[j] != ']' {
				j++
			}
			if j >= len(runes) {
				b.WriteString(`\[`)
				continue
			}
			set := string(runes[i+1 : j])
			set = strings.ReplaceAll(set, `\`, `\\`)
			if strings.HasPrefix(set, "!") {
				set = "^" + set[1:]
			} else if strings.HasPrefix(set, "^") {
				set = `\` + set
			}
			b.WriteString("[" + set + "]")
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString(`$`)
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(`^$`)
	}
	return re
}

type globPart struct {
	re        *regexp.Regexp
	recursive bool
}

func parseGlob(glob string) []globPart {
	if glob == "" {
		glob = "*"
	}
	parts := []globPart{{recursive: true}} // rglob = glob("**/" + pattern)
	for _, part := range strings.Split(strings.ReplaceAll(glob, `\`, "/"), "/") {
		switch part {
		case "", ".":
		case "**":
			parts = append(parts, globPart{recursive: true})
		default:
			parts = append(parts, globPart{re: fnmatchRegexp(part)})
		}
	}
	return parts
}

func matchGlob(parts []globPart, comps []string, dir bool) bool {
	if len(parts) == 0 {
		return len(comps) == 0
	}
	if parts[0].recursive {
		if len(parts) == 1 { // a trailing "**" matches directories only
			return dir
		}
		for i := 0; i <= len(comps); i++ {
			if matchGlob(parts[1:], comps[i:], dir) {
				return true
			}
		}
		return false
	}
	return len(comps) > 0 && parts[0].re.MatchString(comps[0]) && matchGlob(parts[1:], comps[1:], dir)
}

// listFiles is agent._files: the file itself, or the files below root that match
// the glob (pathlib's rglob: any depth, hidden files too, symlinked
// directories not entered), in pathlib's order (by path components), at most
// MaxGrepFiles entries of the listing, skipped directories left out.
func listFiles(root, glob string) []string {
	if info, err := os.Stat(root); err == nil && info.Mode().IsRegular() {
		return []string{root}
	}
	parts := parseGlob(glob)
	type entry struct {
		comps []string
		dir   bool
	}
	var matches []entry
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		comps := strings.Split(filepath.ToSlash(rel), "/")
		if matchGlob(parts, comps, d.IsDir()) {
			matches = append(matches, entry{comps, d.IsDir() || d.Type()&fs.ModeSymlink != 0})
		}
		return nil
	})
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := matches[i].comps, matches[j].comps
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return len(a) < len(b)
	})
	var files []string
	for index, m := range matches {
		if index >= MaxGrepFiles {
			break
		}
		path := filepath.Join(append([]string{root}, m.comps...)...)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		skipped := false
		for _, comp := range m.comps {
			if SkipDirs[comp] {
				skipped = true
				break
			}
		}
		if !skipped {
			files = append(files, path)
		}
	}
	return files
}

var pageMarker = regexp.MustCompile(`^--- page (\d+) of \d+ ---$`)

// Grep is agent.grep: path:line: text for every line of the files below path
// (default the whole workspace) that matches the regular expression, ignoring
// case; in a PDF path:line (page n): text. Go's regexp (RE2) understands most
// of what Python's re does but not look-around or back-references: those give
// "Invalid regular expression: ...".
func (s *Sandbox) Grep(pattern, path, glob string) (string, error) {
	regex, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return "", errorf("Invalid regular expression: %s", strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	root, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	var matches []string
	pdfs := 0
	for _, file := range listFiles(root, glob) {
		page := 0
		pdf := documents.IsPDF(file)
		var lines []string
		if pdf {
			pdfs++
			if pdfs > MaxGrepPDFs {
				continue
			}
			if lines, err = documents.PDFLines(file); err != nil {
				continue // unreadable, or no PDF support
			}
		} else {
			data, err := os.ReadFile(file)
			if err != nil || !utf8.Valid(data) {
				continue // binary
			}
			lines = pySplitlines(universalNewlines(string(data)))
		}
		for number, line := range lines {
			if pdf {
				if marker := pageMarker.FindStringSubmatch(line); marker != nil {
					page, _ = strconv.Atoi(marker[1])
					continue
				}
			}
			if regex.MatchString(line) {
				where := ""
				if page != 0 {
					where = fmt.Sprintf(" (page %d)", page)
				}
				matches = append(matches, fmt.Sprintf("%s:%d%s: %s", s.shown(file), number+1, where,
					runePrefix(pyStrip(line), 300)))
				if len(matches) >= MaxGrepMatches {
					return strings.Join(matches, "\n") + fmt.Sprintf("\n... more than %d matches; narrow the search.", MaxGrepMatches), nil
				}
			}
		}
	}
	more := ""
	if pdfs > MaxGrepPDFs {
		more = fmt.Sprintf("\n(%d more PDFs not searched; give a narrower path or glob.)", pdfs-MaxGrepPDFs)
	}
	out := strings.Join(matches, "\n")
	if out == "" {
		out = "No matches."
	}
	return out + more, nil
}

// ListFiles is agent.list_files: a directory's entries (directories end with /),
// or "<path> (<n> bytes)" for a file.
func (s *Sandbox) ListFiles(path string) (string, error) {
	target, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	if !isDir(target) {
		info, err := os.Stat(target)
		if err != nil {
			return "", osError(err, target)
		}
		return fmt.Sprintf("%s (%d bytes)", s.shown(target), info.Size()), nil
	}
	dir, err := os.ReadDir(target)
	if err != nil {
		return "", osError(err, target)
	}
	names := make([]string, 0, len(dir))
	for _, entry := range dir {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	var entries []string
	for _, name := range names {
		if SkipDirs[name] {
			continue
		}
		if isDir(filepath.Join(target, name)) {
			name += "/"
		}
		entries = append(entries, name)
	}
	more := ""
	if len(entries) > MaxListEntries {
		more = fmt.Sprintf("\n... %d more", len(entries)-MaxListEntries)
		entries = entries[:MaxListEntries]
	}
	return strings.Join(entries, "\n") + more, nil
}

// ViewPage is agent.view_page: the text answer, the image and the file of
// view_page: a PDF page (or a region of it), or an attached picture, within
// the roots like ReadFile. page and region are the raw JSON arguments (nil = not given).
func (s *Sandbox) ViewPage(path string, page, region any) (string, documents.Image, string, error) {
	target, err := s.resolve(path)
	if err != nil {
		return "", documents.Image{}, "", err
	}
	regionName := "full"
	if truthy(region) {
		regionName = pyStr(region)
	}
	part := ""
	if regionName != "full" {
		part = ", " + regionName
	}
	var image documents.Image
	var where string
	docErr := func(err error) error {
		var doc *documents.DocumentError
		if errors.As(err, &doc) {
			return &Error{Msg: pythonRegionQuote(doc.Msg)}
		}
		return err
	}
	switch {
	case documents.IsPDF(target):
		if page == nil {
			return "", image, "", errorf("%s is a PDF: give the page.", s.shown(target))
		}
		number, err := pyInt(page)
		if err != nil {
			return "", image, "", err
		}
		if image, err = documents.RenderPage(target, number, regionName); err != nil {
			return "", image, "", docErr(err)
		}
		total, err := documents.PageCount(target)
		if err != nil {
			return "", image, "", docErr(err)
		}
		where = fmt.Sprintf("Page %d of %d of %s", number, total, s.shown(target))
	case documents.ImageType(target) != "":
		if image, err = documents.LoadImage(target, regionName); err != nil {
			return "", image, "", docErr(err)
		}
		where = s.shown(target)
	default:
		return "", image, "", errorf("%s is neither a PDF nor a picture; read it with read_file.", s.shown(target))
	}
	return fmt.Sprintf("%s (%d×%d px%s); the image follows in the next message.", where, image.Width, image.Height, part), image, target, nil
}

var unknownRegion = regexp.MustCompile(`^Unknown region "(.*)"; use one of `)

// pythonRegionQuote words documents' "Unknown region" error like Python's
// {region!r} (single quotes), which the model has been shown so far.
func pythonRegionQuote(msg string) string {
	m := unknownRegion.FindStringSubmatch(msg)
	if m == nil {
		return msg
	}
	name, err := strconv.Unquote(`"` + m[1] + `"`)
	if err != nil {
		return msg
	}
	return "Unknown region " + pyQuote(name) + msg[len(m[0])-len("; use one of "):]
}

// DescribeAttachment is agent.describe_attachment: one line of the note
// that lists an attachment ("- /a/x.pdf (PDF, 3 pages, 1.2 kB)").
func DescribeAttachment(path string) string {
	if isDir(path) {
		count := len(listFiles(path, ""))
		plus := ""
		if count >= MaxGrepFiles {
			plus = "+"
		}
		return fmt.Sprintf("- %s%c (folder, %d%s files)", path, filepath.Separator, count, plus)
	}
	size := int64(0)
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	kind := documents.Describe(path)
	if kind == "" {
		kind = "text file"
		if isBinary(path) {
			kind = "binary file"
		}
	}
	return fmt.Sprintf("- %s (%s, %.1f kB)", path, kind, float64(size)/1024)
}

// Answer is the result of Call.
type Answer struct {
	Text    string
	Image   *documents.Image // view_page: the picture to send after the round's tool answers
	Path    string           // view_page: the resolved file
	Handled bool             // false: not one of the file tools
}

// Call runs read_file, grep, list_files or view_page the way agent.py's
// dispatch does (argument defaults and coercions; an AgentError, OSError or
// ValueError becomes the text "Error: ..."). Other names are not Handled.
// Python's decorations (events, the images-per-round limit) belong to the loop.
func (s *Sandbox) Call(name string, args map[string]any) Answer {
	str := func(key string) string {
		if v := args[key]; truthy(v) {
			return pyStr(v)
		}
		return ""
	}
	optional := func(key string) string {
		if v := args[key]; v != nil {
			return pyStr(v)
		}
		return ""
	}
	var text string
	var err error
	answer := Answer{Handled: true}
	switch name {
	case "read_file":
		offset, limit := 1, MaxReadLines
		if v := args["offset"]; truthy(v) {
			if offset, err = pyInt(v); err != nil {
				break
			}
		}
		if v := args["limit"]; truthy(v) {
			if limit, err = pyInt(v); err != nil {
				break
			}
		}
		text, err = s.ReadFile(str("path"), offset, limit)
	case "grep":
		text, err = s.Grep(str("pattern"), optional("path"), optional("glob"))
	case "list_files":
		text, err = s.ListFiles(optional("path"))
	case "view_page":
		var image documents.Image
		text, image, answer.Path, err = s.ViewPage(str("path"), args["page"], args["region"])
		if err == nil {
			answer.Image = &image
		}
	default:
		return Answer{}
	}
	if err != nil {
		answer.Text = "Error: " + err.Error()
		answer.Image = nil
		return answer
	}
	answer.Text = text
	return answer
}
