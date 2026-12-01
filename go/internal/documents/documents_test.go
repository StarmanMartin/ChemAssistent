package documents

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pdferrors "github.com/klippa-app/go-pdfium/errors"
)

// TestMain points the state dir at a temp dir for the whole run: nothing of
// the user's is touched, and pdfium's compile cache is made once (the first
// PDF of the run compiles, the others reuse the running engine).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "documents-test-")
	if err != nil {
		panic(err)
	}
	if keep := os.Getenv("DOCUMENTS_TEST_STATE"); keep != "" { // measuring: keep the compile cache between runs
		dir = keep
	}
	for _, name := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		os.Setenv(name, dir)
	}
	code := m.Run()
	Close()
	if os.Getenv("DOCUMENTS_TEST_STATE") == "" {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

// makePDF is tests/pdf_maker.py: one US-letter page per string, its lines in
// Helvetica from the top left, plus a diagonal line (a "figure"). An empty
// string gives a page without text, like a scanned page.
func makePDF(pages ...string) []byte {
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

func writePDF(t *testing.T, name string, pages ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, makePDF(pages...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func paper(t *testing.T) string {
	return writePDF(t, "paper.pdf", "Synthesis of 8a\nScheme 1: the cyclisation", "", "Figure 2 (m/z 312)")
}

// pngPixels is width, height and the decompressed scanlines of a PNG from PNGEncode.
func pngPixels(t *testing.T, data []byte) (int, int, []byte) {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("not a PNG")
	}
	width := int(binary.BigEndian.Uint32(data[16:20]))
	height := int(binary.BigEndian.Uint32(data[20:24]))
	start := bytes.Index(data, []byte("IDAT")) + 4
	length := int(binary.BigEndian.Uint32(data[start-8 : start-4]))
	r, err := zlib.NewReader(bytes.NewReader(data[start : start+length]))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return width, height, raw
}

func wantDocumentError(t *testing.T, err error, contains string) {
	t.Helper()
	var de *DocumentError
	if !errors.As(err, &de) {
		t.Fatalf("want a DocumentError containing %q, got %v", contains, err)
	}
	if !strings.Contains(de.Msg, contains) {
		t.Fatalf("error %q lacks %q", de.Msg, contains)
	}
}

func TestTextPerPageAndLines(t *testing.T) {
	path := paper(t)
	texts, total, err := PDFText(path)
	if err != nil || total != 3 {
		t.Fatalf("%v %d", err, total)
	}
	if texts[0] != "Synthesis of 8a\nScheme 1: the cyclisation" || texts[1] != "" {
		t.Fatalf("texts %q", texts)
	}
	lines, err := PDFLines(path)
	if err != nil {
		t.Fatal(err)
	}
	if lines[0] != "--- page 1 of 3 ---" || lines[1] != "Synthesis of 8a" || lines[2] != "Scheme 1: the cyclisation" {
		t.Fatalf("lines %q", lines)
	}
	if lines[3] != "--- page 2 of 3 ---" || !strings.Contains(lines[4], "view_page shows it") {
		t.Fatalf("lines %q", lines)
	}
	if lines[len(lines)-1] != "Figure 2 (m/z 312)" {
		t.Fatalf("last %q", lines[len(lines)-1])
	}
	if n, err := PageCount(path); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestLongPdfSaysWhereTheTextStops(t *testing.T) {
	path := paper(t)
	old := maxPDFPages
	maxPDFPages = 2
	defer func() { maxPDFPages = old }()
	textCache = nil
	lines, err := PDFLines(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := lines[len(lines)-1]; got != "--- pages 3-3 not extracted (more than 2 pages) ---" {
		t.Fatalf("last line %q", got)
	}
	textCache = nil
}

func TestTextIsCachedUntilTheFileChanges(t *testing.T) {
	path := paper(t)
	textCache = nil
	if _, _, err := PDFText(path); err != nil {
		t.Fatal(err)
	}
	before := opens
	if _, _, err := PDFText(path); err != nil {
		t.Fatal(err)
	}
	if opens != before {
		t.Fatal("the cached text opened the file again")
	}
	if err := os.WriteFile(path, makePDF("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	texts, total, err := PDFText(path)
	if err != nil || total != 1 || len(texts) != 1 || texts[0] != "changed" {
		t.Fatalf("%q %d %v", texts, total, err)
	}
	if opens != before+1 {
		t.Fatalf("opens %d, want %d", opens, before+1)
	}
}

func TestTextCacheKeepsTheNewest(t *testing.T) {
	textCache = nil
	var paths []string
	for i := range TextCacheSize + 1 {
		p := writePDF(t, fmt.Sprintf("p%d.pdf", i), fmt.Sprintf("page %d", i))
		paths = append(paths, p)
		if _, _, err := PDFText(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(textCache) != TextCacheSize {
		t.Fatalf("cache %d", len(textCache))
	}
	before := opens
	PDFText(paths[0]) // the oldest was dropped
	if opens != before+1 {
		t.Fatal("the oldest entry is still cached")
	}
}

func TestRenderPageAndRegions(t *testing.T) {
	path := paper(t)
	image1, err := RenderPage(path, 1, "full")
	if err != nil {
		t.Fatal(err)
	}
	width, height, raw := pngPixels(t, image1.Data)
	if image1.Mime != "image/png" || image1.Width != width || image1.Height != height {
		t.Fatalf("%s %d×%d %d×%d", image1.Mime, image1.Width, image1.Height, width, height)
	}
	if height != ImageMaxSide { // US letter is portrait
		t.Fatalf("height %d", height)
	}
	if want := 612 * float64(height) / 792; float64(width) < want-2 || float64(width) > want+2 {
		t.Fatalf("width %d, want about %.0f", width, want)
	}
	if len(raw) != height*(1+3*width) {
		t.Fatalf("raw %d", len(raw))
	}
	other := false
	for _, b := range raw {
		if b != 0 && b != 255 {
			other = true
			break
		}
	}
	if !other {
		t.Fatal("blank page: text and the line should be drawn")
	}

	top, err := RenderPage(path, 1, "top")
	if err != nil || top.Width != ImageMaxSide || top.Height >= top.Width {
		t.Fatalf("top %dx%d %v", top.Width, top.Height, err)
	}
	corner, err := RenderPage(path, 3, "bottom-right")
	if err != nil || max(corner.Width, corner.Height) != ImageMaxSide {
		t.Fatalf("corner %dx%d %v", corner.Width, corner.Height, err)
	}
	for name := range Regions {
		img, err := RenderPage(path, 1, name)
		if err != nil || max(img.Width, img.Height) < ImageMaxSide-1 || max(img.Width, img.Height) > ImageMaxSide {
			t.Fatalf("%s: %dx%d %v", name, img.Width, img.Height, err)
		}
	}
}

func TestRenderPageErrors(t *testing.T) {
	path := paper(t)
	_, err := RenderPage(path, 4, "full")
	wantDocumentError(t, err, "has 3 pages; page 4 does not exist")
	_, err = RenderPage(path, 0, "full")
	wantDocumentError(t, err, "page 0")
	_, err = RenderPage(path, 1, "middle")
	wantDocumentError(t, err, "Unknown region")
	broken := filepath.Join(t.TempDir(), "broken.pdf")
	os.WriteFile(broken, []byte("%PDF-1.4\nnothing else"), 0o600)
	_, err = PageCount(broken)
	wantDocumentError(t, err, "cannot be read as a PDF")
	one := writePDF(t, "one.pdf", "x")
	_, err = RenderPage(one, 2, "full")
	wantDocumentError(t, err, "has 1 page; page 2")
}

func TestLargeRendersShrink(t *testing.T) {
	path := paper(t)
	full, err := RenderPage(path, 1, "full")
	if err != nil {
		t.Fatal(err)
	}
	limit := len(full.Data) - 1
	old := maxImageBytes
	maxImageBytes = limit
	defer func() { maxImageBytes = old }()
	img, err := RenderPage(path, 1, "full")
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Data) > limit || img.Height >= ImageMaxSide {
		t.Fatalf("%d bytes (limit %d), height %d", len(img.Data), limit, img.Height)
	}
	maxImageBytes = 100
	_, err = RenderPage(path, 1, "full")
	wantDocumentError(t, err, "too large as an image")
}

func TestEncryptedPdfMessage(t *testing.T) {
	err := openError("paper.pdf", pdferrors.ErrPassword)
	wantDocumentError(t, err, "paper.pdf is encrypted (password protected); it cannot be read.")
	err = openError("paper.pdf", errors.New("Failed to load document (PDFium: Incorrect password error)."))
	wantDocumentError(t, err, "is encrypted")
}

func TestCompileCacheIsCreatedInTheStateDir(t *testing.T) {
	paper(t)
	if _, err := PageCount(paper(t)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(CacheDir())
	if err != nil || len(entries) == 0 {
		t.Fatalf("no compile cache in %s: %v", CacheDir(), err)
	}
	if !strings.HasPrefix(CacheDir(), os.Getenv("XDG_STATE_HOME")) && !strings.HasPrefix(CacheDir(), os.Getenv("LOCALAPPDATA")) {
		t.Fatalf("cache dir %s is outside the test state dir", CacheDir())
	}
}

func TestPngEncodeRgbaAndStride(t *testing.T) {
	pixels := append([]byte{255, 0, 0, 255, 0, 0, 255, 128}, make([]byte, 8)...) // 2 px per row, 8 bytes padding
	data, err := PNGEncode(2, 1, 16, pixels, 4)
	if err != nil {
		t.Fatal(err)
	}
	w, h, raw := pngPixels(t, data)
	if w != 2 || h != 1 || !bytes.Equal(raw, append([]byte{0}, pixels[:8]...)) {
		t.Fatalf("%d %d %v", w, h, raw)
	}
	if data[25] != 6 {
		t.Fatalf("colour type %d", data[25])
	}
	if _, err := PNGEncode(1, 1, 1, []byte{0}, 1); err == nil {
		t.Fatal("one channel must fail")
	}
	// The standard library reads what we write.
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, a := img.At(1, 0).RGBA(); r>>8 != 0 || a>>8 != 128 {
		t.Fatalf("pixel %v", img.At(1, 0))
	}
}

func TestImageTypesAndSizes(t *testing.T) {
	png, _ := PNGEncode(3, 2, 9, bytes.Repeat([]byte{0x80}, 18), 3)
	if imageTypeOf(png) != "image/png" {
		t.Fatal("png")
	}
	if w, h, ok := ImageSize(png); !ok || w != 3 || h != 2 {
		t.Fatalf("png size %d %d", w, h)
	}
	gif := append([]byte("GIF89a"), 40, 0, 30, 0)
	if w, h, ok := ImageSize(gif); !ok || w != 40 || h != 30 {
		t.Fatalf("gif %d %d", w, h)
	}
	// SOI, an APP0 segment, then SOF0 with height 200 and width 300.
	jpg := []byte{0xff, 0xd8, 0xff, 0xe0, 0, 4, 'J', 'F', 0xff, 0xc0, 0, 11, 8, 0, 200, 1, 44}
	jpg = append(jpg, make([]byte, 6)...)
	if imageTypeOf(jpg) != "image/jpeg" {
		t.Fatal("jpeg")
	}
	if w, h, ok := ImageSize(jpg); !ok || w != 300 || h != 200 {
		t.Fatalf("jpeg %d %d", w, h)
	}
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X"), make([]byte, 8)...)
	webp = append(webp, 639&255, 639>>8, 0, 479&255, 479>>8, 0)
	if imageTypeOf(webp) != "image/webp" {
		t.Fatal("webp")
	}
	if w, h, ok := ImageSize(webp); !ok || w != 640 || h != 480 {
		t.Fatalf("webp %d %d", w, h)
	}
	if imageTypeOf([]byte("%PDF-1.4")) != "" {
		t.Fatal("pdf is no image")
	}
	if _, _, ok := ImageSize([]byte("x")); ok {
		t.Fatal("size of nothing")
	}
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadImage(t *testing.T) {
	data, _ := PNGEncode(40, 20, 120, bytes.Repeat([]byte{0x10, 0x20, 0x30}, 800), 3)
	path := writeFile(t, "scheme.png", data)
	img, err := LoadImage(path, "full")
	if err != nil {
		t.Fatal(err)
	}
	if img.Mime != "image/png" || img.Width != 40 || img.Height != 20 || !bytes.Equal(img.Data, data) {
		t.Fatalf("%s %dx%d", img.Mime, img.Width, img.Height)
	}
	if !strings.HasPrefix(img.DataURL(), "data:image/png;base64,iVBOR") {
		t.Fatalf("url %.40s", img.DataURL())
	}
	notes := writeFile(t, "notes.txt", []byte("no picture"))
	_, err = LoadImage(notes, "full")
	wantDocumentError(t, err, "not a PNG")
	_, err = LoadImage(path, "middle")
	wantDocumentError(t, err, "Unknown region")
}

// Python crops with Pillow; Go with the standard library.
func TestLoadImageRegion(t *testing.T) {
	data, _ := PNGEncode(40, 20, 120, bytes.Repeat([]byte{0x10, 0x20, 0x30}, 800), 3)
	left, err := LoadImage(writeFile(t, "scheme.png", data), "left")
	if err != nil {
		t.Fatal(err)
	}
	if left.Width != 20 || left.Height != 20 || left.Mime != "image/png" {
		t.Fatalf("%s %dx%d", left.Mime, left.Width, left.Height)
	}
	if w, h, ok := ImageSize(left.Data); !ok || w != 20 || h != 20 {
		t.Fatalf("encoded size %d %d", w, h)
	}
}

func TestLoadImageShrinksLargePicturesAndKeepsJpeg(t *testing.T) {
	big := image.NewRGBA(image.Rect(0, 0, 4000, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 4000; x++ {
			big.Set(x, y, color.RGBA{uint8(x / 16), uint8(y / 4), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, big, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	img, err := LoadImage(writeFile(t, "wide.jpg", buf.Bytes()), "full")
	if err != nil {
		t.Fatal(err)
	}
	if img.Mime != "image/jpeg" || img.Width != ImageMaxSide || img.Height != 400 {
		t.Fatalf("%s %dx%d", img.Mime, img.Width, img.Height)
	}
	if _, err := jpeg.Decode(bytes.NewReader(img.Data)); err != nil {
		t.Fatal(err)
	}
}

func TestLoadImageWebpIsPassedOnOnly(t *testing.T) {
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X"), make([]byte, 8)...)
	webp = append(webp, 639&255, 639>>8, 0, 479&255, 479>>8, 0)
	path := writeFile(t, "a.webp", webp)
	img, err := LoadImage(path, "full")
	if err != nil || img.Mime != "image/webp" || img.Width != 640 {
		t.Fatalf("%s %v", img.Mime, err)
	}
	_, err = LoadImage(path, "left")
	wantDocumentError(t, err, "not supported")
}

func TestDescribe(t *testing.T) {
	if got := Describe(paper(t)); got != "PDF, 3 pages" {
		t.Fatal(got)
	}
	if got := Describe(writeFile(t, "one.pdf", makePDF("x"))); got != "PDF, 1 page" {
		t.Fatal(got)
	}
	png, _ := PNGEncode(3, 2, 9, bytes.Repeat([]byte{0x80}, 18), 3)
	if got := Describe(writeFile(t, "a.png", png)); got != "PNG image, 3×2" {
		t.Fatal(got)
	}
	if got := Describe(writeFile(t, "broken.pdf", []byte("%PDF-1.4 broken"))); got != "PDF, unreadable" {
		t.Fatal(got)
	}
	if got := Describe(writeFile(t, "a.txt", []byte("text"))); got != "" {
		t.Fatal(got)
	}
	if got := Describe(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Fatal(got)
	}
}

func TestIsPdf(t *testing.T) {
	if !IsPDF(paper(t)) || IsPDF(writeFile(t, "a.txt", []byte("text"))) || IsPDF(filepath.Join(t.TempDir(), "x")) {
		t.Fatal("IsPDF")
	}
	if !IsPDF(writeFile(t, "late.pdf", append([]byte("junk\n"), makePDF("x")...))) {
		t.Fatal("header after junk")
	}
}

func TestConcurrentUseIsSerialized(t *testing.T) {
	path := paper(t)
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			_, err := RenderPage(path, 1, "top-left")
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// TestMeasure logs the timings (go test -run Measure -v).
func TestMeasure(t *testing.T) {
	path := paper(t)
	begin := time.Now()
	if _, err := PageCount(path); err != nil {
		t.Fatal(err)
	}
	first := time.Since(begin)
	begin = time.Now()
	img, err := RenderPage(path, 1, "full")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first PDF %v (engine start %v), render 1600 px page %v (%d bytes)", first, StartTime(), time.Since(begin), len(img.Data))
}

// A picture whose header claims more pixels than Pillow would decode is
// refused before decoding (no allocation of width × height pixels).
func TestLoadImageRefusesHugePictures(t *testing.T) {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 40000)
	binary.BigEndian.PutUint32(ihdr[4:], 40000)
	ihdr[8], ihdr[9] = 8, 6 // 8 bit RGBA
	var data bytes.Buffer
	data.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, body []byte) {
		binary.Write(&data, binary.BigEndian, uint32(len(body)))
		data.WriteString(kind)
		data.Write(body)
		binary.Write(&data, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), body...)))
	}
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	path := filepath.Join(t.TempDir(), "huge.png")
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadImage(path, "")
	var docErr *DocumentError
	if !errors.As(err, &docErr) || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("%v", err)
	}
}
