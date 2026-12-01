package uilogic

import (
	"encoding/base64"
	"strings"
)

// DecodeImage is the bytes of a view model's image: base64 for Encoding "base64", else the text itself
// (SVG). ok false when there is none or the base64 is broken.
func DecodeImage(image *Image) (data []byte, ok bool) {
	if image == nil || image.Data == "" {
		return nil, false
	}
	if image.Encoding == "base64" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(image.Data))
		if err != nil {
			return nil, false
		}
		return raw, true
	}
	return []byte(image.Data), true
}

// FitSize is the size an image of width x height gets to fit maxWidth x maxHeight: scaled down, never up
// beyond its own size; a narrower room than 40 px counts as 40 (details_view.pixbuf_from_image).
func FitSize(width, height, maxWidth, maxHeight int) (int, int) {
	if width <= 0 || height <= 0 {
		return width, height
	}
	if maxWidth < 40 {
		maxWidth = 40
	}
	scale := float64(maxWidth) / float64(width)
	if s := float64(maxHeight) / float64(height); s < scale {
		scale = s
	}
	if scale >= 1 {
		return width, height
	}
	return max(1, int(float64(width)*scale)), max(1, int(float64(height)*scale))
}
