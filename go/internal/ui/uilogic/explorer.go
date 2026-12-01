package uilogic

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// Source is what the Explorer and the Details panel need of the ELN (*eln.Source is one).
type Source interface {
	Collections(ctx context.Context) ([]*eln.Node, error)
	Types(ctx context.Context) ([]eln.TypeInfo, error)
	Page(ctx context.Context, collection eln.Collection, typeName string, page, perPage int) (*eln.PageResult, error)
	SaveTypes(shown, known []string) error
	Details(ctx context.Context, typeName string, id int64, collectionID string) (views.Model, error)
	Preview(ctx context.Context, kind string, id int64) (*eln.Image, error)
	Download(ctx context.Context, attachmentID int64, target string, maxBytes int64) (*eln.DownloadResult, error)
}

var _ Source = (*eln.Source)(nil)

// Row kinds of the Explorer's tree (explorer_view.py).
const (
	KindCollection = "collection" // data: *eln.Node
	KindGroup      = "group"      // "Shared with me": a folder without elements of its own
	KindPending    = "pending"    // the child of an unopened collection (gives it an expander)
	KindElement    = "element"    // data: eln.Row
	KindAnchor     = "anchor"     // data: *Anchor (loading / more / error)
	KindNote       = "note"       // "Empty", "No element types chosen"
)

// Anchor states.
const (
	StateLoading = "loading"
	StateMore    = "more"
	StateError   = "error"
)

// Icons (Adwaita symbolic: the Windows bundle has only Adwaita and hicolor).
const (
	FolderIcon  = "folder-symbolic"
	SharedIcon  = "folder-publicshare-symbolic"
	AllIcon     = "view-list-symbolic"
	GenericIcon = "application-x-addon-symbolic" // the generic (LabIMotion) types
)

// TypeIcons are the icons of the built-in types.
var TypeIcons = map[string]string{
	"sample":                              "applications-science-symbolic",
	"reaction":                            "media-playlist-shuffle-symbolic",
	"wellplate":                           "view-grid-symbolic",
	"screen":                              "view-app-grid-symbolic",
	"research_plan":                       "x-office-document-symbolic",
	"cell_line":                           "emoji-nature-symbolic",
	"device_description":                  "applications-engineering-symbolic",
	"sequence_based_macromolecule_sample": "emoji-body-symbolic",
}

// StateIcons are the anchor rows' icons.
var StateIcons = map[string]string{StateLoading: "content-loading-symbolic", StateMore: "view-more-horizontal-symbolic",
	StateError: "dialog-warning-symbolic"}

// TypeIcon is the icon of a type's rows.
func TypeIcon(typeName string) string {
	if icon, ok := TypeIcons[typeName]; ok {
		return icon
	}
	return GenericIcon
}

// Anchor is the data of an anchor row: the next page of one type in one opened collection.
type Anchor struct {
	Collection *eln.Node
	Type       string
	Page       int
	State      string
}

// Plural is explorer_view.plural.
func Plural(label string) string {
	if strings.HasSuffix(label, "s") {
		return label
	}
	return label + "s"
}

// MarkupEscape is GLib's markup_escape_text.
func MarkupEscape(text string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&apos;", `"`, "&quot;").Replace(text)
}

// TypeLabel is the label of a type in this server's list, else its name for people.
func TypeLabel(types []eln.TypeInfo, name string) string {
	for _, t := range types {
		if t.Name == name {
			return t.Label
		}
	}
	return TypeLabelFallback(name)
}

// TypeLabelFallback is name.replace("_", " ").capitalize().
func TypeLabelFallback(name string) string {
	text := strings.ReplaceAll(name, "_", " ")
	if text == "" {
		return ""
	}
	r := []rune(text)
	return strings.ToUpper(string(r[0])) + strings.ToLower(string(r[1:]))
}

// ElementText is the row's markup: "<b>short</b>  name", "#id" when both are empty.
func ElementText(row eln.Row) string {
	name, short := MarkupEscape(row.Name), MarkupEscape(row.ShortLabel)
	var text string
	switch {
	case short != "" && name != "":
		text = "<b>" + short + "</b>  " + name
	case short != "":
		text = "<b>" + short + "</b>"
	default:
		text = name
	}
	if text == "" {
		return "#" + strconv.FormatInt(row.ID, 10)
	}
	return text
}

// LoadingText, MoreText and ErrorText are the anchor row's texts for a type.
func LoadingText(types []eln.TypeInfo, typeName string) string {
	return "<i>Loading " + MarkupEscape(strings.ToLower(Plural(TypeLabel(types, typeName)))) + "…</i>"
}

// MoreText is "More samples… (10 of 25)".
func MoreText(types []eln.TypeInfo, typeName string, loaded, total int) string {
	label := MarkupEscape(strings.ToLower(Plural(TypeLabel(types, typeName))))
	return "<i>More " + label + "… (" + strconv.Itoa(loaded) + " of " + strconv.Itoa(total) + ")</i>"
}

// MoreTooltip is the tooltip of the More row.
func MoreTooltip() string { return "Load the next " + strconv.Itoa(eln.PerPage) }

// ErrorRowText is the anchor row's text after a failed page.
func ErrorRowText(types []eln.TypeInfo, typeName string) string {
	label := MarkupEscape(strings.ToLower(Plural(TypeLabel(types, typeName))))
	return "<i>Could not load " + label + ": click to try again</i>"
}

// Loaded is how many rows a page makes loaded: (page-1) * PerPage + len(items).
func Loaded(page *eln.PageResult) int { return (page.Page-1)*eln.PerPage + len(page.Items) }

// PagesFor is how many pages count rows took (refresh() loads as many again).
func PagesFor(count int) int { return (count + eln.PerPage - 1) / eln.PerPage }

// ErrorText is an error as the Explorer shows it and the release "Change to …" would install
// (eln.Error.Release); other errors show their text.
func ErrorText(err error) (text, release string) {
	var e *eln.Error
	if errors.As(err, &e) {
		return e.Msg, e.Release
	}
	return err.Error(), ""
}

// RowOrder is the position of a type in the list (unknown types go last).
func RowOrder(types []eln.TypeInfo, typeName string) int {
	for i, t := range types {
		if t.Name == typeName {
			return i
		}
	}
	return len(types)
}

// EnabledOrder is the names of `shown` plus/minus one, in the order of `types`.
func EnabledOrder(types []eln.TypeInfo, enabled []string, name string, shown bool) []string {
	names := map[string]bool{}
	for _, n := range enabled {
		names[n] = true
	}
	if shown {
		names[name] = true
	} else {
		delete(names, name)
	}
	var out []string
	for _, t := range types {
		if names[t.Name] {
			out = append(out, t.Name)
		}
	}
	return out
}

// TypesLabel is the Types button's text: "Types (3 of 8)".
func TypesLabel(enabled, types int) string {
	return "Types (" + strconv.Itoa(enabled) + " of " + strconv.Itoa(types) + ")"
}

// Item is explorer_view.describe(): a selected element or collection, with what the chat chip and the
// Details panel need.
type Item struct {
	Text      string // the mention text
	Label     string
	Icon      string
	URL       string
	Kind      string // KindElement or KindCollection
	ID        *int64
	Type      string
	TypeLabel string
	// ShortLabel and Name are the element's (a collection's name is its label).
	ShortLabel string
	Name       string
	Collection string // the collection's path (for a collection its own)
	Shared     bool
	// CollectionID and UpdatedAt are the element's (the Details panel's link and cache key).
	CollectionID *int64
	UpdatedAt    string
	// Linked marks an item opened from a table row's target (not from the selection).
	Linked bool
}

// DescribeElement is describe() of an element row of `collection`.
func DescribeElement(row eln.Row, collection *eln.Node, typeLabel, icon string) Item {
	parts := []string{}
	for _, p := range []string{row.ShortLabel, row.Name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	label := strings.Join(parts, " ")
	if label == "" {
		label = "#" + strconv.FormatInt(row.ID, 10)
	}
	id := row.ID
	return Item{Text: eln.MentionText(typeLabel, &row, collection), Label: label, Icon: icon, URL: row.URL,
		Kind: KindElement, ID: &id, Type: row.Type, TypeLabel: typeLabel, ShortLabel: row.ShortLabel, Name: row.Name,
		Collection: collection.Path, Shared: collection.Shared, CollectionID: collection.ID, UpdatedAt: row.UpdatedAt}
}

// DescribeCollection is describe() of a collection row.
func DescribeCollection(node *eln.Node, icon string) Item {
	return Item{Text: eln.MentionText("", nil, node), Label: node.Path, Icon: icon, URL: node.URL, Kind: KindCollection,
		ID: node.ID, TypeLabel: "Collection", Name: node.Label, Collection: node.Path, Shared: node.Shared}
}

// MenuEntry is one row of the context menu.
type MenuEntry struct {
	Label  string
	Action string // "open", "copy", "mention"
}

// MenuEntries are the context menu's rows for a described row ("Open in Chemotion" and "Copy link" need a
// link, "Mention in message" a chat input).
func MenuEntries(item Item, canMention bool) []MenuEntry {
	var entries []MenuEntry
	if item.URL != "" {
		entries = append(entries, MenuEntry{"Open in Chemotion", "open"}, MenuEntry{"Copy link", "copy"})
	}
	if canMention {
		entries = append(entries, MenuEntry{"Mention in message", "mention"})
	}
	return entries
}

// DetailRows are the short card's rows of an item (explorer.detail_rows).
func DetailRows(item Item) []eln.DetailRow {
	return eln.DetailRows(eln.Described{TypeLabel: item.TypeLabel, ShortLabel: item.ShortLabel, Name: item.Name,
		Collection: item.Collection, Shared: item.Shared, ID: item.ID})
}

// SearchMatches is the type-ahead match of the tree: all of key in label/short label/name, case-folded.
func SearchMatches(key string, fields ...string) bool {
	return strings.Contains(strings.ToLower(strings.Join(fields, " ")), strings.ToLower(key))
}

// CollectionID is the collection id as the details request wants it ("" for none).
func CollectionID(id *int64) string {
	if id == nil {
		return ""
	}
	return strconv.FormatInt(*id, 10)
}
