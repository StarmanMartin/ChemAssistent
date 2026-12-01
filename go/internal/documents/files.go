package documents

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Image is a picture as the model gets it.
type Image struct {
	Data          []byte
	Mime          string
	Width, Height int
}

// DataURL is the picture as a data: URL (the OpenAI image_url form).
func (i Image) DataURL() string {
	return "data:" + i.Mime + ";base64," + base64Std(i.Data)
}

// DocumentError is a problem with a file that is meant for the user (and the
// model): encrypted, broken, a page that does not exist.
type DocumentError struct{ Msg string }

func (e *DocumentError) Error() string { return e.Msg }

func errorf(format string, args ...any) error {
	return &DocumentError{Msg: fmt.Sprintf(format, args...)}
}

// head reads the first n bytes of a file (fewer if it is shorter).
func head(path string, n int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	buf := make([]byte, n)
	got, err := file.Read(buf)
	if err != nil && got == 0 {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	return buf[:got], nil
}

// IsPDF: pdfium, like most readers, accepts the header anywhere in the first kB.
func IsPDF(path string) bool {
	data, err := head(path, 1024)
	return err == nil && bytes.Contains(data, []byte("%PDF-"))
}

// ImageType is the MIME type of a PNG/JPEG/WEBP/GIF file by its first bytes, else "".
func ImageType(path string) string {
	data, err := head(path, 16)
	if err != nil {
		return ""
	}
	return imageTypeOf(data)
}

func imageTypeOf(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	}
	return ""
}

// ImageSize is the width and height from the header of a PNG/JPEG/WEBP/GIF;
// ok is false when the header does not say.
func ImageSize(data []byte) (width, height int, ok bool) {
	be, le := binary.BigEndian, binary.LittleEndian
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		if len(data) >= 24 && string(data[12:16]) == "IHDR" {
			return int(be.Uint32(data[16:20])), int(be.Uint32(data[20:24])), true
		}
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		if len(data) >= 10 {
			return int(le.Uint16(data[6:8])), int(le.Uint16(data[8:10])), true
		}
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		if len(data) < 16 {
			return 0, 0, false
		}
		switch string(data[12:16]) {
		case "VP8 ":
			if len(data) >= 30 {
				return int(le.Uint16(data[26:28])) & 0x3FFF, int(le.Uint16(data[28:30])) & 0x3FFF, true
			}
		case "VP8L":
			if len(data) >= 25 {
				bits := le.Uint32(data[21:25])
				return int(bits&0x3FFF) + 1, int((bits>>14)&0x3FFF) + 1, true
			}
		case "VP8X":
			if len(data) >= 30 {
				w := int(data[24]) | int(data[25])<<8 | int(data[26])<<16
				h := int(data[27]) | int(data[28])<<8 | int(data[29])<<16
				return w + 1, h + 1, true
			}
		}
	case bytes.HasPrefix(data, []byte("\xff\xd8")):
		index := 2
		for index+9 < len(data) {
			if data[index] != 0xFF {
				index++
				continue
			}
			marker := data[index+1]
			if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
				index += 2
				continue
			}
			length := int(be.Uint16(data[index+2 : index+4]))
			// SOF0-15 except DHT (C4), JPG (C8) and DAC (CC).
			if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
				return int(be.Uint16(data[index+7 : index+9])), int(be.Uint16(data[index+5 : index+7])), true
			}
			index += 2 + length
		}
	}
	return 0, 0, false
}

// Describe is "PDF, 12 pages" / "PNG image, 1200×800" for the attachment
// notes, or "" for other files. It never fails (an attachment list must not).
func Describe(path string) string {
	if IsPDF(path) {
		pages, err := PageCount(path)
		if err != nil {
			return "PDF, unreadable"
		}
		return fmt.Sprintf("PDF, %d page%s", pages, plural(pages))
	}
	mime := ImageType(path)
	if mime == "" {
		return ""
	}
	data, _ := head(path, 65536)
	name := strings.ToUpper(strings.TrimPrefix(mime, "image/"))
	if w, h, ok := ImageSize(data); ok {
		return fmt.Sprintf("%s image, %d×%d", name, w, h)
	}
	return name + " image"
}

func plural(n int) string {
	if n != 1 {
		return "s"
	}
	return ""
}

func baseName(path string) string { return filepath.Base(path) }
