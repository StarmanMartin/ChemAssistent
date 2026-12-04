package notebook

import (
	_ "embed"
	"net/url"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

// RoleSetup marks the setup cells at the top of a conversation notebook (G15, owner decision T40): a
// markdown header and the code cell the user runs by hand in JupyterLab before the snippets. They are
// derived from Doc.Setup, ignored on reading and never run by the assistant.
const RoleSetup = "setup"

// Setup is what the setup cell needs (metadata.chemassistent.setup). No credentials: the cell asks for
// the API token with getpass when it runs (T40).
type Setup struct {
	// ELNURL is the Chemotion ELN; "" = no Chemotion (the cell only sets `exchange`).
	ELNURL    string `json:"eln_url,omitempty"`
	VerifyTLS bool   `json:"verify_tls"`
	// ReleaseDir is chemotion_api's folder on the Jupyter server (kernel.Runtime.ReleaseDir, "~/…").
	ReleaseDir string `json:"release_dir,omitempty"`
}

//go:embed setup_chemotion.py
var setupChemotion string

//go:embed setup_exchange.py
var setupExchange string

// SetupHeader is the markdown cell above the setup code.
const SetupHeader = "**Setup** — run the next cell by hand before the cells below (JupyterLab asks for your " +
	"Chemotion API token; it is not stored in the notebook). The assistant never runs it."

// SafeURL is u without user info, query and fragment (a URL is shown in the notebook).
func SafeURL(u string) string {
	u = strings.TrimSpace(u)
	parsed, err := url.Parse(u)
	if err == nil && parsed.Host != "" {
		parsed.User, parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = nil, "", "", false
		return parsed.String()
	}
	// Not an absolute URL (no scheme, say): cut the same parts by hand.
	u, _, _ = strings.Cut(u, "#")
	u, _, _ = strings.Cut(u, "?")
	host, rest, _ := strings.Cut(u, "/")
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if rest != "" || strings.HasSuffix(u, "/") {
		return host + "/" + rest
	}
	return host
}

// SetupCode is the setup cell's source.
func SetupCode(s Setup) string {
	if strings.TrimSpace(s.ELNURL) == "" {
		return strings.TrimRight(setupExchange, "\n")
	}
	release := s.ReleaseDir // "" = unknown: the template falls back to the kernel's chemotion_api
	verify := "True"
	if !s.VerifyTLS {
		verify = "False"
	}
	code := strings.NewReplacer("__ELN_URL__", pyfmt.Quote(SafeURL(s.ELNURL)), "__VERIFY_TLS__", verify,
		"__RELEASE_DIR__", pyfmt.Quote(release)).Replace(setupChemotion)
	return strings.TrimRight(code, "\n")
}

func (b *builder) setup(s Setup) {
	b.markdown(RoleSetup, SetupHeader, nil)
	b.cells = append(b.cells, codeCell{"code", b.id(), map[string]any{"chemassistent": map[string]any{"role": RoleSetup}},
		nil, []any{}, lines(SetupCode(s))})
}

// UserBoxStyle is the inline style of a user message in the notebook (T41): a tinted box with a left
// border, so the user's turns stand out from the answers in JupyterLab.
const UserBoxStyle = "border-left: 4px solid #3584e4; background-color: rgba(53, 132, 228, 0.1); " +
	"padding: 4px 12px; margin: 4px 0; border-radius: 4px;"

// UserBox is the source of a user message cell: the message (markdown) inside the box, a "You" label
// above it, the attached files' names below. Blank lines around the markdown make JupyterLab render it
// inside the div; a "</div" in the message is escaped so it cannot close the box.
func UserBox(text string, paths []string) string {
	var b strings.Builder
	b.WriteString(`<div style="` + UserBoxStyle + `">` + "\n\n**🧑 You**\n\n")
	if body := strings.TrimSpace(escapeDivClose(text)); body != "" {
		b.WriteString(body + "\n\n")
	}
	if len(paths) > 0 {
		names := make([]string, len(paths))
		for i, p := range paths {
			names[i] = "`" + strings.ReplaceAll(baseName(p), "`", "'") + "`"
		}
		b.WriteString("📎 " + strings.Join(names, ", ") + "\n\n")
	}
	b.WriteString("</div>")
	return b.String()
}

func escapeDivClose(s string) string {
	// "</div" is ASCII: compare byte-wise without case so offsets stay those of s (strings.ToLower
	// changes the length of some non-ASCII text).
	const tag = "</div"
	var out strings.Builder
	start := 0
	for i := 0; i+len(tag) <= len(s); i++ {
		if s[i] == '<' && strings.EqualFold(s[i:i+len(tag)], tag) {
			out.WriteString(s[start:i] + "&lt;")
			start = i + 1
		}
	}
	out.WriteString(s[start:])
	return out.String()
}

func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
