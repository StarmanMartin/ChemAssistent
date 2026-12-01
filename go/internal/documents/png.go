package documents

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
)

func base64Std(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// PNGEncode is a PNG of 8-bit RGB (3 channels) or RGBA (4) rows `stride`
// bytes apart (port of png_encode: one IDAT chunk, zlib level 6).
func PNGEncode(width, height, stride int, pixels []byte, channels int) ([]byte, error) {
	if channels != 3 && channels != 4 {
		return nil, errorf("Cannot write a PNG with %d channels.", channels)
	}
	row := width * channels
	if width < 1 || height < 1 || stride < row || len(pixels) < (height-1)*stride+row {
		return nil, errorf("Cannot write a PNG: the pixel data does not fit %d×%d.", width, height)
	}
	var raw bytes.Buffer
	raw.Grow(height * (row + 1))
	for y := 0; y < height; y++ {
		raw.WriteByte(0)
		raw.Write(pixels[y*stride : y*stride+row])
	}
	var packed bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&packed, 6)
	zw.Write(raw.Bytes())
	zw.Close()

	colour := byte(2)
	if channels == 4 {
		colour = 6
	}
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:], uint32(width))
	binary.BigEndian.PutUint32(header[4:], uint32(height))
	header[8], header[9] = 8, colour

	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, payload []byte) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(payload)))
		out.Write(n[:])
		out.WriteString(kind)
		out.Write(payload)
		sum := crc32.ChecksumIEEE(append([]byte(kind), payload...))
		binary.BigEndian.PutUint32(n[:], sum)
		out.Write(n[:])
	}
	chunk("IHDR", header)
	chunk("IDAT", packed.Bytes())
	chunk("IEND", nil)
	return out.Bytes(), nil
}
