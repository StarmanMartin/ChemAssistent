package jupyter

import (
	"fmt"
	"net/url"
	"strings"
)

// SplitURL is the server's base URL and a token from a URL as Jupyter prints it
// (http://host:8888/lab?token=abc gives http://host:8888 and abc).
func SplitURL(raw string) (base, token string) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/"), ""
	}
	token = u.Query().Get("token")
	path := u.Path
	for _, suffix := range []string{"/lab", "/tree", "/notebooks", "/login"} {
		if i := strings.Index(path, suffix); i >= 0 && (len(path) == i+len(suffix) || path[i+len(suffix)] == '/') {
			path = path[:i]
			break
		}
	}
	out := url.URL{Scheme: u.Scheme, User: u.User, Host: u.Host, Path: strings.TrimRight(path, "/")}
	return out.String(), token
}

// quotePath escapes a contents path for a URL like Python's quote(path, safe="/"): everything but
// letters, digits, "_.-~" and the slashes.
func quotePath(p string) string {
	var b strings.Builder
	for _, c := range []byte(strings.Trim(p, "/")) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == '-', c == '~', c == '/':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
