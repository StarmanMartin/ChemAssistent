package agent

import (
	"bytes"
	"fmt"
	"strings"
)

// makeTestPDF is tests/pdf_maker.py: one US-letter page per string, its lines in
// Helvetica from the top left, plus a diagonal line (a "figure"). An empty
// string gives a page without text, like a scanned page.
func makeTestPDF(pages ...string) []byte {
	var objects [][]byte
	add := func(body string) int {
		objects = append(objects, []byte(body))
		return len(objects)
	}
	escape := func(s string) string {
		return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(s)
	}
	font := add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	var contents []int
	for _, text := range pages {
		stream := "72 600 m 300 450 l 4 w S"
		if text != "" {
			var shown []string
			for _, line := range strings.Split(text, "\n") {
				shown = append(shown, "("+escape(line)+") '")
			}
			stream = "BT /F1 12 Tf 72 720 Td 14 TL " + strings.Join(shown, " ") + " ET " + stream
		}
		contents = append(contents, add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream)))
	}
	pagesID := len(objects) + len(pages) + 1
	var kids []string
	for _, content := range contents {
		id := add(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>", pagesID, font, content))
		kids = append(kids, fmt.Sprintf("%d 0 R", id))
	}
	add(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	catalog := add(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesID))

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, body := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n", i+1)
		out.Write(body)
		out.WriteString("\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, catalog, xref)
	return out.Bytes()
}
