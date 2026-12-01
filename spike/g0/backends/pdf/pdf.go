// Package pdf reads PDFs for the agent (text per page, rendering of a region as
// PNG) with go-pdfium in WebAssembly mode: no cgo, no shared library. It ports
// documents.py (pdf_text, pdf_lines, render_page).
package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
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
)

const (
	// documents.py uses 1600; the G0 spec says 1568 (the largest side vision models take
	// without rescaling), the constant is easy to change.
	ImageMaxSide  = 1568
	MaxScale      = 6.0
	MaxImageBytes = 4_000_000
	MaxPDFPages   = 400
)

// Regions are view_page's regions as fractions (left, top, right, bottom).
var Regions = map[string][4]float64{
	"full": {0, 0, 1, 1}, "top": {0, 0, 1, .5}, "bottom": {0, .5, 1, 1},
	"left": {0, 0, .5, 1}, "right": {.5, 0, 1, 1},
	"top-left": {0, 0, .5, .5}, "top-right": {.5, 0, 1, .5},
	"bottom-left": {0, .5, .5, 1}, "bottom-right": {.5, .5, 1, 1},
}

// DocumentError is a user-facing problem with a file (encrypted, broken, bad page).
type DocumentError struct{ Msg string }

func (e *DocumentError) Error() string { return e.Msg }

// Engine owns the wasm runtime. pdfium is not thread-safe: one instance, every call under mu.
type Engine struct {
	mu       sync.Mutex
	pool     pdfium.Pool
	instance pdfium.Pdfium
	// InitTime is how long compiling and instantiating the wasm module took.
	InitTime time.Duration
}

// New starts the runtime (compiles the embedded pdfium.wasm; the slow part).
func New() (*Engine, error) { return NewWithCache("") }

// NewWithCache is New with a wazero compilation cache folder: the compiled
// machine code is kept there, so later starts skip the compile ("" = no cache).
func NewWithCache(cacheDir string) (*Engine, error) {
	start := time.Now()
	config := webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 1}
	if cacheDir != "" {
		cache, err := wazero.NewCompilationCacheWithDir(cacheDir)
		if err != nil {
			return nil, fmt.Errorf("pdfium cache: %w", err)
		}
		config.RuntimeConfig = wazero.NewRuntimeConfig().WithCompilationCache(cache).WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
	}
	pool, err := webassembly.Init(config)
	if err != nil {
		return nil, fmt.Errorf("pdfium: %w", err)
	}
	instance, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("pdfium: %w", err)
	}
	return &Engine{pool: pool, instance: instance, InitTime: time.Since(start)}, nil
}

func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.instance.Close()
	return e.pool.Close()
}

// Document is an open PDF; Close it.
type Document struct {
	e     *Engine
	ref   references.FPDF_DOCUMENT
	name  string
	Pages int
}

func (e *Engine) Open(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	e.mu.Lock()
	defer e.mu.Unlock()
	doc, err := e.instance.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		if errors.Is(err, pdferrors.ErrPassword) {
			return nil, &DocumentError{name + " is encrypted (password protected); it cannot be read."}
		}
		return nil, &DocumentError{fmt.Sprintf("%s cannot be read as a PDF (%v).", name, err)}
	}
	count, err := e.instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		e.instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
		return nil, &DocumentError{fmt.Sprintf("%s cannot be read as a PDF (%v).", name, err)}
	}
	return &Document{e: e, ref: doc.Document, name: name, Pages: count.PageCount}, nil
}

func (d *Document) Close() {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	d.e.instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: d.ref})
}

func (d *Document) page(index int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: d.ref, Index: index}}
}

// Text is the text of each page (at most MaxPDFPages) and the page count (pdf_text).
func (d *Document) Text() ([]string, int, error) {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	n := min(d.Pages, MaxPDFPages)
	texts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		res, err := d.e.instance.GetPageText(&requests.GetPageText{Page: d.page(i)})
		if err != nil {
			return nil, d.Pages, &DocumentError{fmt.Sprintf("%s: page %d: %v", d.name, i+1, err)}
		}
		text := strings.ReplaceAll(strings.ReplaceAll(res.Text, "\r\n", "\n"), "\r", "\n")
		texts = append(texts, strings.TrimRight(text, " \t\r\n"))
	}
	return texts, d.Pages, nil
}

// Lines is pdf_lines: each page after a "--- page n of m ---" line.
func (d *Document) Lines() ([]string, error) {
	texts, total, err := d.Text()
	if err != nil {
		return nil, err
	}
	var lines []string
	for i, t := range texts {
		lines = append(lines, fmt.Sprintf("--- page %d of %d ---", i+1, total))
		if strings.TrimSpace(t) != "" {
			lines = append(lines, strings.Split(t, "\n")...)
		} else {
			lines = append(lines, "(no text on this page: a scan or a figure; view_page shows it)")
		}
	}
	if total > len(texts) {
		lines = append(lines, fmt.Sprintf("--- pages %d-%d not extracted (more than %d pages) ---", len(texts)+1, total, MaxPDFPages))
	}
	return lines, nil
}

// Image is a rendered PNG.
type Image struct {
	Data          []byte
	Mime          string
	Width, Height int
}

// Render renders page (1-based) or a region of it as PNG whose longer side is
// ImageMaxSide pixels (smaller if the PNG would exceed MaxImageBytes), like render_page.
func (d *Document) Render(page int, region string) (*Image, error) {
	r, ok := Regions[region]
	if !ok {
		return nil, &DocumentError{fmt.Sprintf("Unknown region %q; use one of full, top, bottom, left, right, top-left, top-right, bottom-left, bottom-right.", region)}
	}
	if page < 1 || page > d.Pages {
		return nil, &DocumentError{fmt.Sprintf("%s has %d page(s); page %d does not exist.", d.name, d.Pages, page)}
	}
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	size, err := d.e.instance.GetPageSize(&requests.GetPageSize{Page: d.page(page - 1)})
	if err != nil {
		return nil, &DocumentError{fmt.Sprintf("%s: page %d: %v", d.name, page, err)}
	}
	left, top, right, bottom := r[0], r[1], r[2], r[3]
	cropW, cropH := (right-left)*size.Width, (bottom-top)*size.Height
	shown := max(cropW, cropH)
	scale := 1.0
	if shown > 0 {
		scale = min(MaxScale, ImageMaxSide/shown)
	}
	for range 6 {
		req := &requests.RenderPageInPixels{
			Page:  d.page(page - 1),
			Width: max(1, int(cropW*scale+.5)), Height: max(1, int(cropH*scale+.5)),
		}
		if region != "full" {
			req.Crop = &requests.RenderPageCrop{X: left * size.Width, Y: top * size.Height, Width: cropW, Height: cropH}
		}
		res, err := d.e.instance.RenderPageInPixels(req)
		if err != nil {
			return nil, &DocumentError{fmt.Sprintf("%s: page %d: %v", d.name, page, err)}
		}
		data, w, h, err := encode(res.Result.RenderedImage)
		res.Cleanup() // wasm: the pixel buffer is only valid until here
		if err != nil {
			return nil, err
		}
		if len(data) <= MaxImageBytes {
			return &Image{Data: data, Mime: "image/png", Width: w, Height: h}, nil
		}
		scale *= .75
	}
	return nil, &DocumentError{fmt.Sprintf("Page %d of %s is too large as an image.", page, d.name)}
}

func encode(img image.Image) ([]byte, int, int, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	b := img.Bounds()
	return buf.Bytes(), b.Dx(), b.Dy(), nil
}
