package ingest

import (
	"reflect"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// StoredRecords are the records a KG keeps for a dataset of a source: the natural key of each and its cells, the cells of the declared columns in the
// order of the columns of the declaration the records were received with. They are what a candidate set is computed from without reading the source again
// (REQ-219, ADR-0195). When there are more records than were asked for, they are a sample (Sampled): the same records are taken for the same asked size.
type StoredRecords struct {
	// Columns are the names of the declared columns the cells are in the order of; the reader fills it from the declaration it was given.
	Columns []string
	Keys    []string
	Cells   [][]string
	// Total is how many records the KG keeps for the dataset, whether they were all given or not.
	Total   int64
	Sampled bool
}

// RowsOf makes the rows of stored records, with the declared columns that name them. A record whose cells are not as many as the columns is refused: the
// records were received with another declaration.
func RowsOf(r StoredRecords, columns []string) ([]Row, error) {
	out := make([]Row, 0, len(r.Keys))
	for i, key := range r.Keys {
		cells := r.Cells[i]
		if len(cells) != len(columns) {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "a stored record has %d cells and the declaration has %d columns", len(cells), len(columns))
		}
		f := make(map[string]string, len(columns))
		for j, c := range columns {
			f[c] = cells[j]
		}
		out = append(out, Row{Key: key, Line: i + 1, Fields: f})
	}
	return out, nil
}

// SameDeclaration says whether two declarations of a dataset are the same, so that the cells kept for one are the cells the other would have received:
// a changed column, path, parser or option makes the kept records those of another declaration, and they are received again (decl_rev).
func SameDeclaration(a, b Dataset) bool { return reflect.DeepEqual(a, b) }

// ColumnNames are the names of the declared columns of a dataset, in order.
func ColumnNames(d Dataset) []string {
	out := make([]string, len(d.Columns))
	for i, c := range d.Columns {
		out[i] = c.Name
	}
	return out
}
