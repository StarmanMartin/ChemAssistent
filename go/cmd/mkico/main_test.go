package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"testing"
)

func png16(t *testing.T, n int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, n, n))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPack(t *testing.T) {
	a, b := png16(t, 16), png16(t, 256)
	ico, err := pack([][]byte{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint16(ico[4:]) != 2 {
		t.Fatalf("header %v", ico[:6])
	}
	if ico[6] != 16 || ico[22] != 0 { // 256 is stored as 0
		t.Fatalf("sizes %d %d", ico[6], ico[22])
	}
	off := binary.LittleEndian.Uint32(ico[6+12:])
	if !bytes.Equal(ico[off:off+uint32(len(a))], a) {
		t.Fatal("first image not at its offset")
	}
	if _, err := pack([][]byte{png16(t, 300)}); err == nil {
		t.Fatal("300 px must be refused")
	}
}
