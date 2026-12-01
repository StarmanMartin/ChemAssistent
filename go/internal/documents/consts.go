// Package documents gives the agent's read-only tools PDF text and page
// images (port of documents.py).
//
// The model reads a paper with read_file/grep, which get the text of a PDF
// from PDFLines, and looks at a scheme or figure with view_page, which gets a
// PNG from RenderPage (or an attached picture from LoadImage).
//
// pdfium runs as WebAssembly inside the process (go-pdfium on wazero: no cgo,
// no shared library). It starts lazily on the first PDF; the compiled
// machine code is kept in <state dir>/pdfium-cache (owner decision T6), so
// only the very first start pays the compile (seconds), later starts take
// well under a second. pdfium is not thread-safe: one instance, every call
// holds one lock.
package documents

// Limits (documents.py's constants; the unexported vars are what tests change).
const (
	// ImageMaxSide is the longer side of a rendered page or region, in pixels
	// (owner decision T7: 1600, as in Python).
	ImageMaxSide = 1600
	// MaxScale: a tiny page is not blown up beyond this many pixels per PDF point.
	MaxScale = 6.0
	// MaxImageBytes is one image as sent to the model (its data URL is a third larger).
	MaxImageBytes = 4_000_000
	// MaxPDFPages are the pages whose text is extracted; a longer PDF says where it stops.
	MaxPDFPages = 400
	// TextCacheSize is the number of parsed PDFs kept in memory.
	TextCacheSize = 4
)

var (
	maxImageBytes = MaxImageBytes
	maxPDFPages   = MaxPDFPages
)

// Regions are view_page's `region` as (left, top, right, bottom) fractions of the page.
var Regions = map[string][4]float64{
	"full":         {0, 0, 1, 1},
	"top":          {0, 0, 1, .5},
	"bottom":       {0, .5, 1, 1},
	"left":         {0, 0, .5, 1},
	"right":        {.5, 0, 1, 1},
	"top-left":     {0, 0, .5, .5},
	"top-right":    {.5, 0, 1, .5},
	"bottom-left":  {0, .5, .5, 1},
	"bottom-right": {.5, .5, 1, 1},
}

// RegionNames in documents.py's order (for messages).
var RegionNames = []string{"full", "top", "bottom", "left", "right", "top-left", "top-right", "bottom-left", "bottom-right"}

// ImageTypes are the picture formats vision APIs take.
var ImageTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}
