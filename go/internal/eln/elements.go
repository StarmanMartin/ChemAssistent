package eln

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pyStr is str(value) for the scalars a listing holds.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'g', -1, 64)
	case bool:
		if t {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(v)
}

// truthy is Python's truth value of a JSON value.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case string:
		return t != ""
	case bool:
		return t
	case float64:
		return t != 0
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	}
	return true
}

func firstTruthy(values ...any) any {
	for _, v := range values {
		if truthy(v) {
			return v
		}
	}
	return nil
}

// ElementName is the name the ELN shows: a sample without a name shows its molecule.
func ElementName(data map[string]any) string {
	name := firstTruthy(data["name"], data["showed_name"])
	if !truthy(name) {
		if mol, ok := data["molecule"].(map[string]any); ok {
			name = mol["iupac_name"]
		}
	}
	return strings.TrimSpace(pyStr(name))
}

func asInt64(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

// listPage is ExplorerSource.page for one class: GET <route>.json with
// collection_id (Line 3 and a shared collection: sync_collection_id, the ELN 4
// route has no such parameter), page, per_page, el_type, filter_created_at and
// product_only; totals from the X-Total and X-Total-Pages headers.
func (c *Client) listPage(ctx context.Context, klass Class, label string, collection Collection, page, perPage int) (*PageResult, error) {
	typeName := klass.str("name")
	route, key, ok := listRoute(klass)
	if !ok {
		return nil, errf("The Explorer cannot list the element type '%s'.", typeName)
	}
	shared := c.Line == Line3 && collection.Shared
	idKey := "collection_id"
	if shared {
		idKey = "sync_collection_id"
	}
	id := *collection.ID
	query := url.Values{
		"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)},
		"filter_created_at": {"false"}, "product_only": {"false"}, "el_type": {typeName},
		idKey: {strconv.FormatInt(id, 10)},
	}
	var body map[string]any
	header, err := c.getJSON(ctx, route+".json", query, fmt.Sprintf("listing %s of collection %d", typeName, id), &body)
	if err != nil {
		return nil, err
	}
	maxPage, total := 1, -1
	if n, err := strconv.Atoi(header.Get("X-Total-Pages")); err == nil {
		maxPage = n
		if t, err := strconv.Atoi(header.Get("X-Total")); err == nil {
			total = t
		}
	}
	rows, _ := body[key+"s"].([]any)
	routeName := "collection"
	if shared {
		routeName = "scollection" // the web client's route for synced collections
	}
	result := &PageResult{Items: []Row{}, Page: page}
	for _, r := range rows {
		data, ok := r.(map[string]any)
		if !ok {
			continue
		}
		result.Items = append(result.Items, listRow(c.base, routeName, id, typeName, label, data))
	}
	if total < 0 {
		result.More = page < maxPage
		result.Total = (page-1)*perPage + len(result.Items)
		if result.More {
			result.Total++
		}
	} else {
		result.Total = total
		result.More = page*perPage < total
	}
	return result, nil
}

func listRow(host, route string, collectionID int64, typeName, label string, data map[string]any) Row {
	itemID, _ := asInt64(data["id"])
	name := ElementName(data)
	short := pyStr(data["short_label"])
	tooltip := []string{strings.TrimSpace(label + " " + short), "id " + pyStr(data["id"])}
	if name != "" {
		tooltip = []string{tooltip[0], name, tooltip[1]}
	}
	var mol map[string]any
	if m, ok := data["molecule"].(map[string]any); ok {
		mol = m
	}
	if formula := firstTruthy(data["sum_formula"], mol["sum_formular"]); formula != nil {
		tooltip = append(tooltip, "Formula "+pyStr(formula))
	}
	if truthy(data["updated_at"]) {
		tooltip = append(tooltip, "Updated "+pyStr(data["updated_at"]))
	}
	return Row{ID: itemID, Type: typeName, ShortLabel: short, Name: name, UpdatedAt: pyStr(data["updated_at"]),
		URL:     fmt.Sprintf("%s/mydb/%s/%d/%s/%d", host, route, collectionID, typeName, itemID),
		Tooltip: strings.Join(tooltip, "\n")}
}

// element is the line's getter: GET <route>/<id>.json and the record out of the answer.
func (c *Client) element(ctx context.Context, classes map[string]Class, typeName string, id int64, collectionID string) (*Raw, error) {
	raw := &Raw{Type: typeName}
	var route, key string
	bare := false
	generic := false
	if b, ok := builtins[typeName]; ok {
		if c.Line == Line3 && !b.Line3 {
			raw.Data, raw.Unsupported = map[string]any{"id": float64(id)}, true
			return raw, nil
		}
		if _, ok := classes[typeName]; !ok {
			return nil, errf("Chemotion answered with an error: The server has no element type \"%s\".", typeName)
		}
		route, key, bare = b.URL, b.Key, b.Bare
	} else {
		klass, ok := classes[typeName]
		if !ok || !klass.Generic() || PseudoTypes[typeName] {
			raw.Data, raw.Unsupported = map[string]any{"id": float64(id)}, true
			return raw, nil
		}
		route, key, generic = genericURL, genericKey, true
		raw.Class = map[string]any{}
		for k, v := range klass {
			if k != "properties_template" {
				raw.Class[k] = v
			}
		}
	}
	if collectionID != "" {
		raw.URL = fmt.Sprintf("%s/mydb/collection/%s/%s/%d", c.base, collectionID, typeName, id)
	}
	var answer map[string]any
	// views.ParseJSON: numbers stay json.Number and every object remembers its
	// key order, which three of the views depend on (see views.OrderKey).
	if _, err := c.getJSON(ctx, fmt.Sprintf("%s/%d.json", route, id), nil, fmt.Sprintf("loading %s %d", typeName, id), (*orderedJSON)(&answer)); err != nil {
		return nil, err
	}
	raw.Attachments = answer["attachments"]
	record := answer
	if !bare {
		var ok bool
		if record, ok = answer[key].(map[string]any); !ok {
			return nil, fmt.Errorf("loading %s %d: the answer has no %q", typeName, id, key)
		}
	}
	raw.Data = record
	if generic {
		if klassData, ok := record["element_klass"].(map[string]any); ok {
			if actual, ok := klassData["name"].(string); ok && actual != typeName {
				return nil, fmt.Errorf("Element %d is a \"%s\", not a \"%s\". The server looks a generic element up by id alone, so the id, not the type, decides what you get.", id, actual, typeName)
			}
		} else {
			data := make(map[string]any, len(record)+1)
			for k, v := range record {
				data[k] = v
			}
			data["element_klass"] = raw.Class
			raw.Data = data
		}
	}
	return raw, nil
}

// pySplitExt is os.path.splitext(name)[1].lower() on the path without its query.
func pyExt(p string) string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	base := path.Base(p)
	ext := path.Ext(base)
	if ext == base { // ".hidden" has no extension
		return ""
	}
	return strings.ToLower(ext)
}

var rasterTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif"}

func isRasterMime(mime string) bool {
	for _, m := range rasterTypes {
		if m == mime {
			return true
		}
	}
	return false
}

// toValidUTF8 decodes like Python's errors="replace": every undecodable byte is one U+FFFD.
func toValidUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			out.WriteRune(utf8.RuneError)
		} else {
			out.Write(b[:size])
		}
		b = b[size:]
	}
	return out.String()
}

// ImageOf is explorer._image_of: an Image from a response (`contentType` may
// be ""); ErrUnsupportedImage for anything that is no SVG, PNG, JPEG or GIF.
func ImageOf(p string, content []byte, contentType string) (Image, error) {
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	ext := pyExt(p)
	if strings.Contains(mime, "svg") || ext == ".svg" {
		return Image{Mime: ImageMime, Data: toValidUTF8(content)}, nil
	}
	if !isRasterMime(mime) {
		mime = rasterTypes[ext]
	}
	if mime == "" {
		return Image{}, fmt.Errorf("%w for %s", ErrUnsupportedImage, p)
	}
	return Image{Mime: mime, Data: base64.StdEncoding.EncodeToString(content), Encoding: "base64"}, nil
}

// readLimited reads at most limit bytes; tooLarge is true when there was more.
func readLimited(r io.Reader, limit int64) (data []byte, tooLarge bool, err error) {
	data, err = io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, nil
	}
	return data, false, nil
}

// image GETs a server path (not under /api: the structure and scheme files).
func (c *Client) image(ctx context.Context, p string) (Image, error) {
	resp, err := c.do(ctx, p, nil)
	if err != nil {
		return Image{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Image{}, c.statusError(resp, p, "")
	}
	content, big, err := readLimited(resp.Body, MaxImageBytes)
	if err != nil {
		return Image{}, &ConnectError{fmt.Sprintf("The image %s broke off: %v", p, err)}
	}
	if big {
		return Image{}, &ImageTooLargeError{Name: "element"}
	}
	return ImageOf(p, content, resp.Header.Get("Content-Type"))
}
