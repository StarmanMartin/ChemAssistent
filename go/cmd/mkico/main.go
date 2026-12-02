// Command mkico packs PNG files into a Windows .ico (PNG-compressed entries, Windows Vista and later):
//
//	mkico out.ico 16.png 32.png 48.png 256.png
//
// The Windows build (go/build/windows/build.sh) renders the app's SVG to these sizes with
// rsvg-convert; the .ico is the exe's icon (windres) and the shortcuts' icon.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
	"os"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: mkico out.ico in.png...")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "mkico:", err)
		os.Exit(1)
	}
}

func run(out string, pngs []string) error {
	var files [][]byte
	for _, p := range pngs {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, data)
	}
	ico, err := pack(files)
	if err != nil {
		return err
	}
	return os.WriteFile(out, ico, 0o644)
}

// pack builds the .ico bytes from PNG images (each at most 256x256).
func pack(pngs [][]byte) ([]byte, error) {
	if len(pngs) == 0 {
		return nil, errors.New("no images")
	}
	var buf bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&buf, le, [3]uint16{0, 1, uint16(len(pngs))}) // reserved, type icon, count
	offset := 6 + 16*len(pngs)
	for i, data := range pngs {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("image %d: %w", i+1, err)
		}
		if cfg.Width > 256 || cfg.Height > 256 {
			return nil, fmt.Errorf("image %d is %dx%d, at most 256x256", i+1, cfg.Width, cfg.Height)
		}
		dim := func(n int) byte { // 0 means 256
			if n == 256 {
				return 0
			}
			return byte(n)
		}
		buf.Write([]byte{dim(cfg.Width), dim(cfg.Height), 0, 0})
		_ = binary.Write(&buf, le, [2]uint16{1, 32}) // planes, bits per pixel
		_ = binary.Write(&buf, le, [2]uint32{uint32(len(data)), uint32(offset)})
		offset += len(data)
	}
	for _, data := range pngs {
		buf.Write(data)
	}
	return buf.Bytes(), nil
}
