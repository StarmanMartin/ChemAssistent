package eln

import (
	"strconv"

	"github.com/StarmanMartin/ChemAssistent/go/internal/detailslogic"
)

// MentionText is explorer.mention_text: what "Mention in message" puts into the
// chat input, enough for the agent to find the element (type name and id) or the
// collection (path, id). item nil: the collection itself.
func MentionText(typeLabel string, item *Row, collection *Node) string {
	var id detailslogic.ID
	if collection.ID != nil {
		id = *collection.ID
	}
	where := detailslogic.Collection{Path: collection.Path, Shared: collection.Shared, ID: id}
	if item == nil {
		return detailslogic.MentionText(typeLabel, nil, where)
	}
	return detailslogic.MentionText(typeLabel, &detailslogic.MentionItem{
		Type: item.Type, ID: item.ID, ShortLabel: item.ShortLabel, Name: item.Name}, where)
}

// Described is the part of the Explorer's describe() dict that DetailRows reads.
type Described struct {
	TypeLabel  string
	ShortLabel string
	Name       string
	Collection string // the collection's path
	Shared     bool
	ID         *int64
}

// DetailRow is one (label, value) row of the Details panel's short card.
type DetailRow struct{ Label, Value string }

// DetailRows are the rows of the Details panel for one described item: Type,
// Short label, Name, Collection, Shared (only when true), ID. Empty values are
// left out.
func DetailRows(item Described) []DetailRow {
	id := ""
	if item.ID != nil {
		id = strconv.FormatInt(*item.ID, 10)
	}
	shared := ""
	if item.Shared {
		shared = "yes"
	}
	candidates := []DetailRow{{"Type", item.TypeLabel}, {"Short label", item.ShortLabel}, {"Name", item.Name},
		{"Collection", item.Collection}, {"Shared", shared}, {"ID", id}}
	rows := []DetailRow{}
	for _, row := range candidates {
		if row.Value != "" {
			rows = append(rows, row)
		}
	}
	return rows
}
