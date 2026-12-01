package documents

import (
	"bytes"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	_ "image/png" // registers the PNG decoder for image.Decode
	"math"
	"os"
)

// LoadImage is an attached PNG/JPEG/WEBP/GIF as the model gets it: as it is
// when it fits, else (and for a region) cropped and shrunk.
//
// Python does that with Pillow; here the Go standard library does it, which
// reads PNG, JPEG and GIF (the first frame). WEBP can only be passed on as it
// is: a WEBP that is too large or a region of one is refused with a message.
func LoadImage(path, region string) (Image, error) {
	if region == "" {
		region = "full"
	}
	box, ok := Regions[region]
	if !ok {
		return Image{}, regionError(region)
	}
	name := baseName(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return Image{}, errorf("%s cannot be read as a picture (%v).", name, err)
	}
	head := data
	if len(head) > 16 {
		head = head[:16]
	}
	mime := imageTypeOf(head)
	if mime == "" {
		return Image{}, errorf("%s is not a PNG, JPEG, WEBP or GIF picture.", name)
	}
	w, h, _ := ImageSize(data)
	if region == "full" && len(data) <= maxImageBytes && max(w, h) <= 2*ImageMaxSide {
		return Image{data, mime, w, h}, nil
	}
	if mime == "image/webp" {
		kind := "WEBP"
		if region != "full" {
			return Image{}, errorf("Showing part of a %s picture is not supported; view the whole picture (region \"full\").", kind)
		}
		if len(data) <= maxImageBytes {
			return Image{data, mime, w, h}, nil
		}
		return Image{}, errorf("%s is too large to show (%.1f MB) and a %s picture cannot be shrunk.", name, float64(len(data))/1e6, kind)
	}
	// The header first: decoding allocates width × height pixels (several
	// times over below), so a huge or forged one must not get that far
	// (Pillow refuses such "decompression bombs" in Python).
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil &&
		int64(cfg.Width)*int64(cfg.Height) > maxDecodePixels {
		return Image{}, errorf("%s is too large to show (%d×%d pixels).", name, cfg.Width, cfg.Height)
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Image{}, errorf("%s cannot be read as a picture (%v).", name, err)
	}
	if mime == "image/gif" {
		if g, err := gif.DecodeAll(bytes.NewReader(data)); err == nil && len(g.Image) > 0 {
			picture = g.Image[0]
		}
	}
	bounds := picture.Bounds()
	bw, bh := bounds.Dx(), bounds.Dy()
	rect := image.Rect(
		bounds.Min.X+int(math.Round(box[0]*float64(bw))), bounds.Min.Y+int(math.Round(box[1]*float64(bh))),
		bounds.Min.X+int(math.Round(box[2]*float64(bw))), bounds.Min.Y+int(math.Round(box[3]*float64(bh))))
	if rect.Empty() {
		return Image{}, errorf("%s is too small to show part of it.", name)
	}
	part := toNRGBA(picture, rect)
	part = shrink(part, ImageMaxSide)
	_, isYCbCr := picture.(*image.YCbCr)
	_, isGray := picture.(*image.Gray)
	var out []byte
	kind := "image/png"
	if mime == "image/jpeg" && (isYCbCr || isGray) {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, part, &jpeg.Options{Quality: 90}); err != nil {
			return Image{}, errorf("%s cannot be read as a picture (%v).", name, err)
		}
		out, kind = buf.Bytes(), "image/jpeg"
	} else {
		out, _, _, err = encodeImage(part)
		if err != nil {
			return Image{}, err
		}
	}
	return Image{out, kind, part.Bounds().Dx(), part.Bounds().Dy()}, nil
}

// maxDecodePixels is the largest picture LoadImage decodes: Pillow's limit
// (2 × Image.MAX_IMAGE_PIXELS), where it raises DecompressionBombError.
const maxDecodePixels = 2 * 89_478_485

func toNRGBA(src image.Image, rect image.Rectangle) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	return dst
}

// shrink scales src down (area average) so that its longer side is at most side.
func shrink(src *image.NRGBA, side int) *image.NRGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if max(sw, sh) <= side {
		return src
	}
	ratio := float64(side) / float64(max(sw, sh))
	dw, dh := max(1, int(float64(sw)*ratio+.5)), max(1, int(float64(sh)*ratio+.5))
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0, y1 := y*sh/dh, max(y*sh/dh+1, (y+1)*sh/dh)
		for x := 0; x < dw; x++ {
			x0, x1 := x*sw/dw, max(x*sw/dw+1, (x+1)*sw/dw)
			var r, g, b, a, weight int
			for yy := y0; yy < y1; yy++ {
				row := src.Pix[yy*src.Stride:]
				for xx := x0; xx < x1; xx++ {
					p := row[xx*4 : xx*4+4]
					alpha := int(p[3])
					r += int(p[0]) * alpha
					g += int(p[1]) * alpha
					b += int(p[2]) * alpha
					a += alpha
					weight++
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			if a > 0 {
				o[0], o[1], o[2] = byte(r/a), byte(g/a), byte(b/a)
			}
			o[3] = byte(a / weight)
		}
	}
	return dst
}
