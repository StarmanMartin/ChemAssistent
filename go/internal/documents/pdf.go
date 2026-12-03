package documents

import (
	"errors"
	"fmt"
	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
	"image"
	"image/draw"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pdfium "github.com/klippa-app/go-pdfium"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// lock guards the engine and every call into pdfium (it is not thread-safe),
// and the text cache.
var lock sync.Mutex

var (
	engine    pdfium.Pdfium
	pool      pdfium.Pool
	started   bool
	startTime time.Duration // how long the last engine start took (measurements)
	opens     int           // documents opened so far (tests: the text cache)
)

// CacheDir is where wazero keeps the compiled pdfium (owner decision T6).
func CacheDir() string { return filepath.Join(paths.StateDir(), "pdfium-cache") }

// StartTime is how long compiling and instantiating pdfium took (0 before the first PDF).
func StartTime() time.Duration {
	lock.Lock()
	defer lock.Unlock()
	return startTime
}

// startEngine starts pdfium; the caller holds lock.
func startEngine() error {
	if started {
		return nil
	}
	begin := time.Now()
	// Stdout/Stderr discarded: go-pdfium defaults to os.Stdout, and a windowed Windows exe has no
	// console handles, so the WebAssembly runtime refused to start ("GetFileType /dev/stdout: The
	// handle is invalid"). pdfium writes nothing we use.
	config := webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 1, Stdout: io.Discard, Stderr: io.Discard}
	dir := CacheDir()
	if err := os.MkdirAll(dir, 0o700); err == nil {
		if cache, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
			// A custom RuntimeConfig must switch exception handling on again
			// (the module needs it), else the compile fails.
			config.RuntimeConfig = wazero.NewRuntimeConfig().WithCompilationCache(cache).
				WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
		}
	}
	p, err := webassembly.Init(config)
	if err != nil {
		return errorf("PDF support could not be started (%v).", err)
	}
	instance, err := p.GetInstance(60 * time.Second)
	if err != nil {
		p.Close()
		return errorf("PDF support could not be started (%v).", err)
	}
	pool, engine, started = p, instance, true
	startTime = time.Since(begin)
	return nil
}

// Close stops pdfium (it starts again on the next PDF). Mainly for tests and shutdown.
func Close() {
	lock.Lock()
	defer lock.Unlock()
	if started {
		engine.Close()
		pool.Close()
		started = false
	}
	textCache = nil
}

// openError turns pdfium's error into the user's message.
func openError(name string, err error) error {
	if errors.Is(err, pdferrors.ErrPassword) || strings.Contains(strings.ToLower(err.Error()), "password") {
		return errorf("%s is encrypted (password protected); it cannot be read.", name)
	}
	return errorf("%s cannot be read as a PDF (%v).", name, err)
}

// open returns the document with its page count; the caller holds lock and closes it.
func open(path string) (references.FPDF_DOCUMENT, int, error) {
	name := filepath.Base(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, errorf("%s cannot be read as a PDF (%v).", name, err)
	}
	if err := startEngine(); err != nil {
		return "", 0, err
	}
	opens++
	doc, err := engine.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return "", 0, openError(name, err)
	}
	count, err := engine.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		engine.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		return "", 0, openError(name, err)
	}
	return doc.Document, count.PageCount, nil
}

func closeDoc(doc references.FPDF_DOCUMENT) {
	engine.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc})
}

func pageOf(doc references.FPDF_DOCUMENT, index int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: index}}
}

// PageCount is the number of pages of a PDF.
func PageCount(path string) (int, error) {
	lock.Lock()
	defer lock.Unlock()
	doc, total, err := open(path)
	if err != nil {
		return 0, err
	}
	closeDoc(doc)
	return total, nil
}

type cacheKey struct {
	path  string
	size  int64
	mtime int64
}

type cacheEntry struct {
	key   cacheKey
	texts []string
	total int
}

var textCache []cacheEntry // least recently used first

// PDFText is the text of each page (at most MaxPDFPages) and the page count.
// It is cached by path, size and mtime: read_file pages through a paper call by call.
func PDFText(path string) ([]string, int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	key := cacheKey{abs, info.Size(), info.ModTime().UnixNano()}

	lock.Lock()
	defer lock.Unlock()
	for i, entry := range textCache {
		if entry.key == key {
			textCache = append(append(textCache[:i:i], textCache[i+1:]...), entry) // most recent last
			return append([]string(nil), entry.texts...), entry.total, nil
		}
	}
	doc, total, err := open(path)
	if err != nil {
		return nil, 0, err
	}
	defer closeDoc(doc)
	name := filepath.Base(path)
	texts := make([]string, 0, min(total, maxPDFPages))
	for i := 0; i < min(total, maxPDFPages); i++ {
		res, err := engine.GetPageText(&requests.GetPageText{Page: pageOf(doc, i)})
		if err != nil {
			return nil, 0, errorf("%s cannot be read as a PDF (page %d: %v).", name, i+1, err)
		}
		text := strings.ReplaceAll(strings.ReplaceAll(res.Text, "\r\n", "\n"), "\r", "\n")
		texts = append(texts, strings.TrimRight(text, " \t\n\r\f\v"))
	}
	textCache = append(textCache, cacheEntry{key, append([]string(nil), texts...), total})
	for len(textCache) > TextCacheSize {
		textCache = textCache[1:]
	}
	return texts, total, nil
}

// PDFLines is the text of a PDF as lines, each page after a "--- page n of m ---"
// line (read_file numbers and pages these; grep searches them).
func PDFLines(path string) ([]string, error) {
	texts, total, err := PDFText(path)
	if err != nil {
		return nil, err
	}
	var lines []string
	for i, text := range texts {
		lines = append(lines, fmt.Sprintf("--- page %d of %d ---", i+1, total))
		if strings.TrimSpace(text) != "" {
			lines = append(lines, strings.Split(text, "\n")...)
		} else {
			lines = append(lines, "(no text on this page: a scan or a figure; view_page shows it)")
		}
	}
	if total > len(texts) {
		lines = append(lines, fmt.Sprintf("--- pages %d-%d not extracted (more than %d pages) ---", len(texts)+1, total, maxPDFPages))
	}
	return lines, nil
}

func regionError(region string) error {
	// Python's repr() quoting, as documents.py says it.
	return errorf("Unknown region %s; use one of %s.", pyfmt.Quote(region), strings.Join(RegionNames, ", "))
}

// RenderPage renders page (1-based) or a part of it (Regions) as a PNG whose
// longer side is ImageMaxSide pixels (smaller if the PNG would exceed MaxImageBytes).
func RenderPage(path string, page int, region string) (Image, error) {
	if region == "" {
		region = "full"
	}
	box, ok := Regions[region]
	if !ok {
		return Image{}, regionError(region)
	}
	name := filepath.Base(path)
	lock.Lock()
	defer lock.Unlock()
	doc, total, err := open(path)
	if err != nil {
		return Image{}, err
	}
	defer closeDoc(doc)
	if page < 1 || page > total {
		return Image{}, errorf("%s has %d page%s; page %d does not exist.", name, total, plural(total), page)
	}
	size, err := engine.GetPageSize(&requests.GetPageSize{Page: pageOf(doc, page-1)})
	if err != nil {
		return Image{}, errorf("%s cannot be read as a PDF (page %d: %v).", name, page, err)
	}
	left, top, right, bottom := box[0], box[1], box[2], box[3]
	cropW, cropH := (right-left)*size.Width, (bottom-top)*size.Height
	scale := 1.0
	if shown := max(cropW, cropH); shown > 0 {
		scale = min(MaxScale, ImageMaxSide/shown)
	}
	for range 6 {
		// Like pypdfium2's page.render(): the whole page at ceil(w*s) x ceil(h*s),
		// the region cut out at whole-pixel offsets (each crop edge rounded up on
		// its own). go-pdfium's own crop fits the region into the box instead,
		// which can lose a pixel.
		pageW, pageH := ceilPx(size.Width*scale), ceilPx(size.Height*scale)
		x0, y0 := ceilPx(left*size.Width*scale), ceilPx(top*size.Height*scale)
		width := pageW - x0 - ceilPx((1-right)*size.Width*scale)
		height := pageH - y0 - ceilPx((1-bottom)*size.Height*scale)
		req := &requests.RenderPageInPixels{
			Page:  pageOf(doc, page-1),
			Width: max(1, pageW), Height: max(1, pageH),
		}
		res, err := engine.RenderPageInPixels(req)
		if err != nil {
			return Image{}, errorf("%s cannot be read as a PDF (page %d: %v).", name, page, err)
		}
		rendered := image.Image(res.Result.RenderedImage)
		if region != "full" {
			bounds := rendered.Bounds()
			cut := image.Rect(x0, y0, x0+max(1, width), y0+max(1, height)).Add(bounds.Min).Intersect(bounds)
			if sub, ok := rendered.(interface {
				SubImage(image.Rectangle) image.Image
			}); ok {
				rendered = sub.SubImage(cut)
			}
		}
		data, w, h, err := encodeImage(rendered)
		res.Cleanup() // wasm: the pixel buffer is only valid until here
		if err != nil {
			return Image{}, err
		}
		if len(data) <= maxImageBytes {
			return Image{Data: data, Mime: "image/png", Width: w, Height: h}, nil
		}
		scale *= .75
	}
	return Image{}, errorf("Page %d of %s is too large as an image.", page, name)
}

// encodeImage writes an opaque picture as RGB PNG, one with transparency as RGBA.
func encodeImage(img image.Image) ([]byte, int, int, error) {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(nrgba, nrgba.Bounds(), img, bounds.Min, draw.Src)
	channels := 3
	for i := 3; i < len(nrgba.Pix); i += 4 {
		if nrgba.Pix[i] != 255 {
			channels = 4
			break
		}
	}
	pixels, stride := nrgba.Pix, nrgba.Stride
	if channels == 3 {
		stride = w * 3
		pixels = make([]byte, 0, h*stride)
		for i := 0; i < len(nrgba.Pix); i += 4 {
			pixels = append(pixels, nrgba.Pix[i:i+3]...)
		}
	}
	data, err := PNGEncode(w, h, stride, pixels, channels)
	return data, w, h, err
}

// pixels rounds a size up like pypdfium2 does (at least 1).
func pixels(v float64) int { return max(1, ceilPx(v)) }

// ceilPx is pypdfium2's plain math.ceil (no slack: 1600.0000000000002 is
// 1601 there too; 0 stays 0 for an uncropped edge). With the full-page render
// and the cut-out, every region has pypdfium2's size; the pixels match except
// a few-pixel strip at a cut edge (pdfium clips while drawing, Go cuts after).
func ceilPx(v float64) int { return int(math.Ceil(v)) }
