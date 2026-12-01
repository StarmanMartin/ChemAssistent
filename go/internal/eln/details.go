package eln

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// Details is ExplorerSource.details: the view model (internal/views) of one
// element, read only. The element's JSON and its images are loaded in one
// request (a 401 logs in again and repeats both). A type without a view on this
// ELN line, or a type that is neither built in nor generic on the server, gives
// views.Stub; a generic type (LabIMotion) is shown from its layers with its
// class as element_klass. The URL needs the collection the element is shown in
// ("" gives no URL). Notes about images that could not be loaded are appended
// to the model's notes, and the previews of its analyses are remembered for
// Preview("analysis", id).
func (s *Source) Details(ctx context.Context, typeName string, id int64, collectionID string) (views.Model, error) {
	type result struct {
		raw    *Raw
		images map[string]views.Image
		notes  []string
	}
	got, err := call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (result, error) {
		classes, _, err := sess.allClasses(ctx)
		if err != nil {
			return result{}, err
		}
		raw, err := sess.cli.element(ctx, classes, typeName, id, collectionID)
		if err != nil {
			return result{}, err
		}
		out := result{raw: raw}
		if raw.Unsupported || raw.Class != nil { // a generic element has no images
			return out, nil
		}
		loaded, err := loadImages(ctx, sess, typeName, views.ImageRefs(typeName, raw.Data))
		if err != nil {
			return result{}, err
		}
		out.images = make(map[string]views.Image, len(loaded.images))
		for key, image := range loaded.images {
			out.images[key] = views.Image{Mime: image.Mime, Data: image.Data, Encoding: image.Encoding}
		}
		out.notes = loaded.notes
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	if got.raw.Unsupported {
		return views.Stub(typeName, got.raw.Data), nil
	}
	model := views.View(typeName, got.raw.Data, got.images, got.raw.URL)
	s.RememberPreviews(previewsOf(model))
	if len(got.notes) > 0 {
		model["notes"] = append(append([]string{}, notesOf(model)...), got.notes...)
	}
	return model, nil
}

func notesOf(model views.Model) []string {
	notes, _ := model["notes"].([]string)
	return notes
}

// previewsOf is _remember_previews' input: analysis id -> preview attachment id
// of the model's analyses sections.
func previewsOf(model views.Model) map[int64]int64 {
	found := map[int64]int64{}
	sections, _ := model["sections"].([]views.Section)
	for _, section := range sections {
		if section["kind"] != "analyses" {
			continue
		}
		analyses, _ := section["analyses"].([]map[string]any)
		for _, analysis := range analyses {
			attachment, ok := anyInt64(analysis["preview_attachment"])
			if !ok {
				continue
			}
			if analysisID, ok := anyInt64(analysis["id"]); ok {
				found[analysisID] = attachment
			}
		}
	}
	return found
}

// anyInt64 reads an id the way Python's int() does for the ids of the ELN.
func anyInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		return int64(x), x == float64(int64(x))
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}
