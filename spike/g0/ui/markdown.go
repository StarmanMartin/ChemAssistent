package main

import (
	"fmt"
	"regexp"
	"strings"
)

// GTK-free port of app.py's markdown_markup(): the Markdown models write (code
// blocks, tables, headings, lists, inline code, bold, links) as Pango markup.
// Unclosed code blocks (while an answer streams in) are closed.

var (
	reInlineCode = regexp.MustCompile("(`[^`]+`)")
	reBold       = regexp.MustCompile(`\*\*(.+?)\*\*`)
	reLink       = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	reHeading    = regexp.MustCompile(`^#{1,6}\s+(.*)`)
	reItem       = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)`)
	reTableRule  = regexp.MustCompile(`^:?-{2,}:?$`)
	reTableStrip = regexp.MustCompile("\\*\\*|`")
)

// escapeMarkup is g_markup_escape_text for valid UTF-8.
func escapeMarkup(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&apos;", `"`, "&quot;").Replace(s)
}

// inlineMarkup: `code`, **bold** and [links](https://...) of one line.
func inlineMarkup(text string) string {
	var sb strings.Builder
	last := 0
	flush := func(part string) {
		part = escapeMarkup(part)
		part = reBold.ReplaceAllString(part, "<b>$1</b>")
		part = reLink.ReplaceAllString(part, `<a href="$2">$1</a>`)
		sb.WriteString(part)
	}
	for _, loc := range reInlineCode.FindAllStringIndex(text, -1) {
		flush(text[last:loc[0]])
		sb.WriteString("<tt>" + escapeMarkup(text[loc[0]+1:loc[1]-1]) + "</tt>")
		last = loc[1]
	}
	flush(text[last:])
	return sb.String()
}

func splitCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	var cells []string
	for _, cell := range strings.Split(line, "|") {
		cells = append(cells, strings.TrimSpace(reTableStrip.ReplaceAllString(cell, "")))
	}
	return cells
}

func runeLen(s string) int { return len([]rune(s)) }

// tableMarkup: a Markdown table as aligned monospace text.
func tableMarkup(lines []string) string {
	var rows [][]string
	for _, line := range lines {
		row := splitCells(line)
		rule := true
		for _, c := range row {
			if !reTableRule.MatchString(c) {
				rule = false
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
			widths[i] = max(widths[i], runeLen(c))
		}
	}
	var text []string
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = c + strings.Repeat(" ", widths[i]-runeLen(c))
		}
		text = append(text, strings.TrimRight(strings.Join(cells, "  "), " "))
	}
	return fmt.Sprintf("<tt><b>%s</b>\n%s</tt>", escapeMarkup(text[0]), escapeMarkup(strings.Join(text[1:], "\n")))
}

// MarkdownMarkup converts Markdown to Pango markup.
func MarkdownMarkup(text string) string {
	var out []string
	var code []string
	inCode := false
	var table []string
	flushTable := func() {
		if len(table) > 0 {
			out = append(out, tableMarkup(table))
			table = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			flushTable()
			if !inCode {
				inCode, code = true, nil
			} else {
				out = append(out, "<tt>"+escapeMarkup(strings.Join(code, "\n"))+"</tt>")
				inCode = false
			}
			continue
		}
		if inCode {
			code = append(code, line)
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "|") {
			table = append(table, line)
			continue
		}
		flushTable()
		if m := reHeading.FindStringSubmatch(line); m != nil {
			out = append(out, "<b>"+inlineMarkup(m[1])+"</b>")
		} else if m := reItem.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+"• "+inlineMarkup(m[2]))
		} else {
			out = append(out, inlineMarkup(line))
		}
	}
	if inCode {
		out = append(out, "<tt>"+escapeMarkup(strings.Join(code, "\n"))+"</tt>")
	}
	flushTable()
	return strings.TrimSpace(strings.Join(out, "\n"))
}

var reFence = regexp.MustCompile("(?s)```python\\n(.*?)```")

// ExtractCode returns the first ```python block of an answer.
func ExtractCode(text string) (string, bool) {
	m := reFence.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return strings.TrimRight(m[1], "\n"), true
}

var reAnchor = regexp.MustCompile(`<a href="[^"]*">|</a>`)

// labelMarkupForCheck maps GtkLabel's <a> links to <u> so that plain Pango
// (pango_parse_markup does not know <a>; only GtkLabel does) can validate it.
// app.py's Pango.parse_markup() check rejects every answer with a link; this
// port does not.
func labelMarkupForCheck(markup string) string {
	return reAnchor.ReplaceAllStringFunc(markup, func(s string) string {
		if s == "</a>" {
			return "</u>"
		}
		return "<u>"
	})
}
