// Package markdown turns the Markdown models write (code blocks, tables, headings, lists,
// inline code, bold, links) into Pango markup, byte for byte like app.py's markdown_markup().
// It is GTK-free (a plain pure-Go package, testable with CGO_ENABLED=0).
//
// Python's re and str methods use Unicode whitespace (str.isspace), Go's \s and TrimSpace
// differ in a few code points; the helpers below follow Python.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// pySpace is the content of a character class matching what Python's \s and str.isspace()
// match.
const pySpace = `\t\n\x0b\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

var (
	reInlineCode = regexp.MustCompile("(`[^`]+`)")
	reBold       = regexp.MustCompile(`\*\*(.+?)\*\*`)
	reLink       = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)` + pySpace + `]+)\)`)
	reHeading    = regexp.MustCompile(`^#{1,6}[` + pySpace + `]+(.*)`)
	reItem       = regexp.MustCompile(`^([` + pySpace + `]*)[-*+][` + pySpace + `]+(.*)`)
	reTableRule  = regexp.MustCompile(`^:?-{2,}:?$`)
	reTableStrip = regexp.MustCompile("\\*\\*|`")
	reLinkOpen   = regexp.MustCompile(`<a[` + pySpace + `][^>]*>`)
)

func isPySpace(r rune) bool {
	switch {
	case r >= 0x09 && r <= 0x0d, r >= 0x1c && r <= 0x20:
		return true
	case r == 0x85, r == 0xa0, r == 0x1680, r >= 0x2000 && r <= 0x200a:
		return true
	case r == 0x2028, r == 0x2029, r == 0x202f, r == 0x205f, r == 0x3000:
		return true
	}
	return false
}

// Strip is Python's str.strip() (Unicode whitespace).
func Strip(s string) string  { return strings.TrimFunc(s, isPySpace) }
func strip(s string) string  { return Strip(s) }
func lstrip(s string) string { return strings.TrimLeftFunc(s, isPySpace) }
func rstrip(s string) string { return strings.TrimRightFunc(s, isPySpace) }

// Escape is GLib.markup_escape_text.
func Escape(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			sb.WriteString("&amp;")
		case r == '<':
			sb.WriteString("&lt;")
		case r == '>':
			sb.WriteString("&gt;")
		case r == '\'':
			sb.WriteString("&apos;")
		case r == '"':
			sb.WriteString("&quot;")
		case (r >= 0x1 && r <= 0x8) || (r >= 0xb && r <= 0xc) || (r >= 0xe && r <= 0x1f) ||
			(r >= 0x7f && r <= 0x84) || (r >= 0x86 && r <= 0x9f):
			fmt.Fprintf(&sb, "&#x%x;", r)
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// inlineMarkup: `code`, **bold** and [links](https://...) of one Markdown line.
func inlineMarkup(text string) string {
	var sb strings.Builder
	last := 0
	flush := func(part string) {
		part = Escape(part)
		part = reBold.ReplaceAllString(part, "<b>${1}</b>")
		part = reLink.ReplaceAllString(part, `<a href="${2}">${1}</a>`)
		sb.WriteString(part)
	}
	for _, loc := range reInlineCode.FindAllStringIndex(text, -1) {
		flush(text[last:loc[0]])
		sb.WriteString("<tt>" + Escape(text[loc[0]+1:loc[1]-1]) + "</tt>")
		last = loc[1]
	}
	flush(text[last:])
	return sb.String()
}

// tableMarkup: a Markdown table as aligned monospace text.
func tableMarkup(lines []string) string {
	var rows [][]string
	for _, line := range lines {
		var row []string
		for _, cell := range strings.Split(strings.Trim(strip(line), "|"), "|") {
			row = append(row, strip(reTableStrip.ReplaceAllString(cell, "")))
		}
		rule := true
		for _, c := range row {
			if !reTableRule.MatchString(c) {
				rule = false
				break
			}
		}
		if !rule {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	widths := make([]int, cols)
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	text := make([]string, len(rows))
	for n, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = c + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c))
		}
		text[n] = rstrip(strings.Join(cells, "  "))
	}
	return "<tt><b>" + Escape(text[0]) + "</b>\n" + Escape(strings.Join(text[1:], "\n")) + "</tt>"
}

// Markup converts Markdown to Pango markup (app.markdown_markup). Unclosed blocks (while the
// answer streams in) are closed.
func Markup(text string) string {
	var out []string
	var code []string
	inCode := false
	var table []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strip(line), "```") {
			if len(table) > 0 {
				out = append(out, tableMarkup(table))
				table = nil
			}
			if !inCode {
				inCode, code = true, nil
			} else {
				out = append(out, "<tt>"+Escape(strings.Join(code, "\n"))+"</tt>")
				inCode = false
			}
			continue
		}
		if inCode {
			code = append(code, line)
			continue
		}
		if strings.HasPrefix(lstrip(line), "|") {
			table = append(table, line)
			continue
		}
		if len(table) > 0 {
			out = append(out, tableMarkup(table))
			table = nil
		}
		if m := reHeading.FindStringSubmatch(line); m != nil {
			out = append(out, "<b>"+inlineMarkup(m[1])+"</b>")
		} else if m := reItem.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+"• "+inlineMarkup(m[2]))
		} else {
			out = append(out, inlineMarkup(line))
		}
	}
	if inCode {
		out = append(out, "<tt>"+Escape(strings.Join(code, "\n"))+"</tt>")
	}
	if len(table) > 0 {
		out = append(out, tableMarkup(table))
	}
	return strip(strings.Join(out, "\n"))
}

// CheckableMarkup is markup with every <a …>…</a> made a <span>…</span>: plain Pango (unlike
// GtkLabel) does not know <a>, so this is what a validity check must see (details_logic.checkable_markup).
func CheckableMarkup(markup string) string {
	return strings.ReplaceAll(reLinkOpen.ReplaceAllString(markup, "<span>"), "</a>", "</span>")
}
