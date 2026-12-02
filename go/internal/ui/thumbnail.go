package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// ThumbnailSize is the longer side of what the model looked at with view_page (THUMBNAIL_SIZE).
const ThumbnailSize = 240

// ThumbnailWidget is a view_page image (PNG/JPEG/...) at most ThumbnailSize large; a click
// opens the file it shows. nil when the data is no image.
func ThumbnailWidget(data []byte, path string) gtk.IWidget {
	loader, err := gdk.PixbufLoaderNew()
	if err != nil {
		return nil
	}
	if _, err := loader.Write(data); err != nil {
		_ = loader.Close()
		return nil
	}
	if err := loader.Close(); err != nil {
		return nil
	}
	pb, err := loader.GetPixbuf()
	if err != nil || pb == nil {
		return nil
	}
	w, h := pb.GetWidth(), pb.GetHeight()
	if scale := float64(ThumbnailSize) / float64(max(w, h)); scale < 1 {
		small, err := pb.ScaleSimple(max(1, round(float64(w)*scale)), max(1, round(float64(h)*scale)), gdk.INTERP_BILINEAR)
		if err == nil {
			pb = small
		}
	}
	btn, _ := gtk.ButtonNew()
	btn.SetRelief(gtk.RELIEF_NONE)
	btn.SetHAlign(gtk.ALIGN_START)
	img, _ := gtk.ImageNewFromPixbuf(pb)
	btn.Add(img)
	btn.SetTooltipText("Open " + baseName(path))
	btn.Connect("clicked", func() { OpenURL(gtkx.FileURI(path)) })
	return btn
}

func round(x float64) int { return int(x + 0.5) }
