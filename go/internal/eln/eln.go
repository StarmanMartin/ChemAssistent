// Package eln is the Explorer's and the Details panel's client of the Chemotion
// ELN REST API (G4), ported from explorer.py, explorer_helper.py and what
// chemotion_api's getters do. It talks REST directly (no helper process, no
// Python): login (API token first, user and password as the fallback), the
// collection tree, the element types, one page of elements of one type in one
// collection, one element's raw JSON, images by server path, attachment
// previews and downloads.
//
// Both ELN lines are served: ELN 3.1 (chemotionapi v312: roots.json,
// syncCollections, sync_collection_id) and ELN 4.x (v401/v402: the flat
// /api/v1/collections/ listing). The line is read from the public /about page.
//
// Only GET requests are made, besides the password login (POST).
//
// The package returns raw JSON (Raw) and loads images by path; turning that
// into view models is internal/views' job (joined in G4 round 2).
package eln

import (
	"errors"
	"fmt"
	"strings"
)

// Per-request defaults (explorer.py).
const (
	// PerPage is the page size of the Explorer's listings.
	PerPage = 10
	// RequestSeconds is how long one request may take (REQUEST_TIMEOUT_S).
	RequestSeconds = 120
	// DownloadSeconds is how long a file download may take (DOWNLOAD_TIMEOUT_S).
	DownloadSeconds = 600
	// MaxImageBytes is the largest structure/scheme image that is loaded (element_views.MAX_IMAGE_BYTES).
	MaxImageBytes = 2_000_000
	// MaxPreviewBytes is the largest analysis preview (element_views.MAX_PREVIEW_BYTES).
	MaxPreviewBytes = 5_000_000
	// ImageMime is the MIME type of an SVG image (element_views.IMAGE_MIME).
	ImageMime = "image/svg+xml"
)

// DefaultTypes are shown while nothing was chosen (config explorer_types empty).
var DefaultTypes = []string{"sample", "reaction", "research_plan", "wellplate", "screen"}

// Texts the user sees (explorer.py).
const (
	NotConfigured = "Chemotion is not set up yet: enter URL and an API token or user and password in the settings."
	LoginFailed   = "Login to Chemotion failed: check the API token or user and password in the settings."
	AllLabel      = "All"
	SharedLabel   = "Shared with me"
)

// Error is a failure the tab shows as it is: the message is for the user
// (ExplorerError). Release is the chemotionapi release that fits the server
// when the message says the installed one does not ("Change to <release>").
type Error struct {
	Msg     string
	Release string
}

func (e *Error) Error() string { return e.Msg }

func errf(format string, args ...any) *Error { return &Error{Msg: fmt.Sprintf(format, args...)} }

// HTTPError is a request the server answered with an error status
// (chemotion_api's ChemotionRequestError: "<status> -> <snippet> [<method> <url>] (<context>)").
type HTTPError struct {
	Status  int
	Method  string
	URL     string
	Snippet string
	Context string
}

func (e *HTTPError) Error() string {
	text := fmt.Sprintf("%d -> %s [%s %s]", e.Status, e.Snippet, e.Method, e.URL)
	if e.Context != "" {
		text += " (" + e.Context + ")"
	}
	return text
}

// ConnectError is a request that never got an answer.
type ConnectError struct{ Msg string }

func (e *ConnectError) Error() string { return e.Msg }

// errUnauthorized is a login or token the ELN refused (Python's PermissionError).
type unauthorizedError struct{ Msg string }

func (e *unauthorizedError) Error() string { return e.Msg }

// IsUnauthorized reports whether err means the session expired or was refused
// (a 401, a refused login or token, an expired token).
func IsUnauthorized(err error) bool {
	var http *HTTPError
	if errors.As(err, &http) && http.Status == 401 {
		return true
	}
	var refused *unauthorizedError
	return errors.As(err, &refused)
}

// Image is an image as the views take it: SVG as text, others base64
// (element_views.IMAGE).
type Image struct {
	Mime     string `json:"mime"`
	Data     string `json:"data"`
	Encoding string `json:"encoding,omitempty"` // "base64" or empty (text)
}

// Raw is one element as the server sent it (the seam to internal/views).
type Raw struct {
	// Type is the element type name asked for.
	Type string
	// Data is the element's JSON record (the response's type key; for a cell
	// line the whole answer, as chemotion_api does). For a generic element
	// without an element_klass object it has the class (see Class) in it.
	Data map[string]any
	// Class is the LabIMotion class definition (the server's klasses.json
	// entry without properties_template) for a generic element, else nil.
	Class map[string]any
	// Attachments is the detail response's top-level "attachments" (nil if none).
	Attachments any
	// URL is the web client's link ("" without a collection id).
	URL string
	// Unsupported is true when no view exists: the type is neither built in on
	// this ELN line nor generic on this server (the views make a stub).
	Unsupported bool
}

// ImageTooLargeError says an image exceeded the limit; Name is "structure", "scheme", ….
type ImageTooLargeError struct{ Name string }

func (e *ImageTooLargeError) Error() string { return ImageTooLargeText(e.Name) }

// ImageTooLargeText is element_views.image_too_large.
func ImageTooLargeText(name string) string {
	return fmt.Sprintf("The %s image is larger than 2 MB and is not shown.", name)
}

// ErrUnsupportedImage: the answer is no SVG, PNG, JPEG or GIF.
var ErrUnsupportedImage = errors.New("unsupported image type")

// SizeText is "12 B", "3.4 kB", "5.0 MB" (decimal units, as the ELN shows file sizes).
func SizeText(size int64) string {
	if size < 1000 {
		return fmt.Sprintf("%d B", size)
	}
	value := float64(size)
	for _, unit := range []string{"kB", "MB", "GB"} {
		value /= 1000
		if value < 1000 || unit == "GB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%d B", size)
}

func trimSlash(s string) string { return strings.TrimRight(s, "/") }
