// Package detailslogic is the GUI-free logic of the Details panel (port of
// details_logic.py, standard library only) plus explorer.mention_text, which
// it builds on.
package detailslogic

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Separator is what element_views joins the subtitle's parts with.
const Separator = " · "

// Limits shared with element_views (M9).
const (
	MaxPreviewBytes  = 5_000_000
	MaxDownloadBytes = 50_000_000
)

// MaxNameChars is the longest file or folder name sanitizeName makes.
const MaxNameChars = 120

// JupyterSubfolder is the folder below the exchange folder for downloads.
const JupyterSubfolder = "chemotion"

// ID is an element, collection, analysis or attachment id. JSON decoding gives
// float64, the Explorer's rows int; nil is Python's None (shown as "None").
type ID = any

// Item is what the Explorer's describe() gives for an element (the fields the
// Details logic reads).
type Item struct {
	Type         string
	ID           ID
	ShortLabel   string
	Name         string
	Text         string // the element's reference text ("Mention in message")
	Collection   string // the collection's path
	Shared       bool
	CollectionID ID
}

// Collection is the collection part of a mention.
type Collection struct {
	Path   string
	Shared bool
	ID     ID
}

// Model is the part of a detail view's model that linkedMention reads.
// ShortLabel and Name are nil when the model has no such key (Python's None).
type Model struct {
	Title      string
	Subtitle   string
	ShortLabel *string
	Name       *string
}

// Analysis and File are the parts of the Details model the mentions and paths use.
type Analysis struct {
	ID   ID
	Name string
}

// File is an attachment of a dataset.
type File struct {
	ID   ID
	Name string
}

// MentionItem is the element of MentionText.
type MentionItem struct {
	Type       string
	ID         ID
	ShortLabel string
	Name       string
}

// idText is Python's str() of an id.
func idText(id ID) string {
	switch v := id.(type) {
	case nil:
		return "None"
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e15 {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(id)
}

// jsonString is json.dumps(text, ensure_ascii=False).
// Written here rather than with encoding/json, which always escapes U+2028 and
// U+2029 (Python writes them as they are).
func jsonString(text string) string {
	var buf strings.Builder
	buf.WriteByte('"')
	for _, r := range text { // invalid UTF-8 becomes U+FFFD, as encoding/json does
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
	return buf.String()
}

// MentionText is explorer.mention_text: what "Mention in message" puts into
// the chat input, enough for the agent to find the element (type name and id)
// or the collection (path, id). item nil: the collection itself.
func MentionText(typeLabel string, item *MentionItem, collection Collection) string {
	where := "collection"
	if collection.Shared {
		where = "shared collection"
	}
	path := jsonString(collection.Path)
	if item == nil {
		return fmt.Sprintf("%s %s (id %s)", where, path, idText(collection.ID))
	}
	words := []string{strings.ToLower(typeLabel)}
	if item.ShortLabel != "" {
		words = append(words, item.ShortLabel)
	}
	if item.Name != "" {
		words = append(words, jsonString(item.Name))
	}
	return fmt.Sprintf("%s (%s id %s in %s %s)", strings.Join(words, " "), item.Type, idText(item.ID), where, path)
}

// TypeLabel is the type name for people: "research_plan" -> "Research plan"
// (Python's capitalize: first letter upper, the rest lower).
func TypeLabel(typeName string) string {
	text := strings.TrimSpace(strings.ReplaceAll(typeName, "_", " "))
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + strings.ToLower(text[size:])
}

// LinkedCollection is the collection (path, shared, id) of the element a trail
// started from, taken from its describe() item (or the one a link item
// inherited it into).
func LinkedCollection(origin Item) Collection {
	return Collection{Path: origin.Collection, Shared: origin.Shared, ID: origin.CollectionID}
}

// InheritCollection gives the fields a linked item takes over from the view it
// was opened from (no type, id or labels).
func InheritCollection(origin Item) Item {
	return Item{Collection: origin.Collection, Shared: origin.Shared, CollectionID: origin.CollectionID}
}

// LinkedMention is the "Mention in message" text of a detail view opened from a
// link, from the view model (short_label/name if it has them, else the
// subtitle's first part and the title) and the collection the item inherited;
// "" when the item has no id, type or collection to name.
func LinkedMention(item Item, model Model) string {
	if item.ID == nil || item.Type == "" || item.Collection == "" {
		return ""
	}
	title := strings.TrimSpace(model.Title)
	short := ""
	if model.ShortLabel != nil {
		short = strings.TrimSpace(*model.ShortLabel)
	}
	if short == "" && model.ShortLabel == nil {
		first, _, _ := strings.Cut(model.Subtitle, Separator)
		short = strings.TrimSpace(first)
	}
	name := title
	if model.Name != nil {
		name = strings.TrimSpace(*model.Name)
	}
	if name == short {
		name = ""
	}
	entry := MentionItem{Type: item.Type, ID: item.ID, ShortLabel: short, Name: name}
	return MentionText(TypeLabel(item.Type), &entry, LinkedCollection(item))
}

// ElementText is the element's reference text: an Item's Text, a
// map[string]any's "text", or a string as it is.
func ElementText(element any) string {
	switch v := element.(type) {
	case Item:
		return v.Text
	case *Item:
		if v != nil {
			return v.Text
		}
	case map[string]any:
		if text, ok := v["text"].(string); ok {
			return text
		}
	case string:
		return v
	}
	return ""
}

// AnalysisMention is the "Mention in message" text of an analysis, a reference
// only, e.g. `analysis "NMR 1" (analysis id 12) of sample API-12 "Ethanol" (…)`.
func AnalysisMention(element any, analysis Analysis) string {
	of := ElementText(element)
	text := fmt.Sprintf("analysis %s (analysis id %s)", jsonString(analysis.Name), idText(analysis.ID))
	if of != "" {
		return text + " of " + of
	}
	return text
}

// FileMention is the text for a file: `file "x.jdx" (attachment id 34) of …`.
func FileMention(element any, analysis Analysis, file File) string {
	of := ElementText(element)
	text := fmt.Sprintf("file %s (attachment id %s)", jsonString(file.Name), idText(file.ID))
	if of != "" {
		return text + " of " + of
	}
	return text
}

func number(size any) (float64, bool) {
	switch v := size.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case int32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}
	return 0, false
}

// HumanSize: 1234 -> "1.2 kB", 52_000_000 -> "52 MB" (decimal units, like the
// limits); "" for what is no number.
func HumanSize(size any) string {
	value, ok := number(size)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	for _, unit := range []string{"B", "kB", "MB", "GB"} {
		if value < 1000 || unit == "GB" {
			if unit == "B" {
				return fmt.Sprintf("%d B", int64(value))
			}
			if value < 10 {
				return fmt.Sprintf("%.1f %s", value, unit)
			}
			return fmt.Sprintf("%.0f %s", value, unit)
		}
		value /= 1000
	}
	return ""
}

// NeedsConfirmation is true for a file above MaxDownloadBytes (ask the user first).
func NeedsConfirmation(size any) bool {
	switch v := size.(type) {
	case int:
		return int64(v) > MaxDownloadBytes
	case int64:
		return v > MaxDownloadBytes
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return err == nil && n > MaxDownloadBytes
	}
	f, ok := number(size)
	return ok && !math.IsNaN(f) && math.Trunc(f) > MaxDownloadBytes
}

var (
	unsafeName    = regexp.MustCompile("[\\\\/:*?\"<>|\\x00-\\x1f]")
	windowsDevice = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}
	linkOpen      = regexp.MustCompile(`<a\s[^>]*>`)
)

func init() {
	for n := 1; n <= 9; n++ {
		windowsDevice[fmt.Sprintf("COM%d", n)] = true
		windowsDevice[fmt.Sprintf("LPT%d", n)] = true
	}
}

// SanitizeName is a safe file or folder name: no path separators, controls or
// reserved characters, no leading dots or trailing dots/spaces, at most
// MaxNameChars characters (the extension kept). `fallback` is used for an
// empty result.
func SanitizeName(name, fallback string) string {
	text := strings.TrimSpace(unsafeName.ReplaceAllString(name, "_"))
	text = strings.TrimRight(strings.TrimLeft(text, ". "), ". ")
	if utf8.RuneCountInString(text) > MaxNameChars {
		stem, ext := "", ""
		dot := strings.LastIndex(text, ".")
		if dot >= 0 {
			stem, ext = text[:dot], text[dot+1:]
		}
		if dot >= 0 && utf8.RuneCountInString(ext) > 0 && utf8.RuneCountInString(ext) <= 12 {
			text = string([]rune(stem)[:max(0, MaxNameChars-utf8.RuneCountInString(ext)-1)]) + "." + ext
		} else {
			text = string([]rune(text)[:MaxNameChars])
		}
	}
	// Windows device names (also with an extension: "nul.txt") are no files there.
	first, _, _ := strings.Cut(text, ".")
	if windowsDevice[strings.ToUpper(strings.TrimSpace(first))] {
		text = "_" + text
	}
	if text == "" {
		return fallback
	}
	return text
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// UniquePath is folder/name, or `name (2).ext`, `name (3).ext` … when it exists.
func UniquePath(folder, name string) string {
	path := filepath.Join(folder, name)
	if !exists(path) {
		return path
	}
	stem, ext := name, ""
	if dot := strings.LastIndex(name, "."); dot > 0 { // a dot with a stem before it
		stem, ext = name[:dot], name[dot:]
	}
	for n := 2; ; n++ {
		candidate := filepath.Join(folder, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if !exists(candidate) {
			return candidate
		}
	}
}

// ElementFolderName is the folder name of an element below chemotion/: its
// short label, else `<type>-<id>`.
func ElementFolderName(item Item) string {
	short := strings.TrimSpace(item.ShortLabel)
	if short == "" {
		kind := item.Type
		if kind == "" {
			kind = "element"
		}
		short = kind + "-" + idText(item.ID)
	}
	return SanitizeName(short, "file")
}

// JupyterPath is where "Download to JupyterLab" writes:
// <exchange>/chemotion/<element>/<analysis>/<file> (sanitised, unique).
func JupyterPath(exchange string, item Item, analysis Analysis, file File) string {
	folder := filepath.Join(exchange, JupyterSubfolder, ElementFolderName(item),
		SanitizeName(analysis.Name, "analysis-"+idText(analysis.ID)))
	return UniquePath(folder, SanitizeName(file.Name, "attachment-"+idText(file.ID)))
}

// OpenPath is where "Open" keeps a file: <downloads>/<attachment id>/<file name>.
func OpenPath(downloads string, file File) string {
	return filepath.Join(downloads, SanitizeName(idText(file.ID), "0"), SanitizeName(file.Name, "file"))
}

// RelativeToExchange is path relative to the exchange folder with forward
// slashes, or the path itself when it lies elsewhere.
func RelativeToExchange(exchange, path string) string {
	rel, err := filepath.Rel(exchange, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// CheckableMarkup is `markup` with every <a …>…</a> made a <span>…</span>.
// Pango.parse_markup() does not know <a href="…">: only a Gtk.Label's own
// markup parser does, so links are checked as plain spans.
func CheckableMarkup(markup string) string {
	return strings.ReplaceAll(linkOpen.ReplaceAllString(markup, "<span>"), "</a>", "</span>")
}
