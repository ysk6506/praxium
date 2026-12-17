package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// What a reader of the raw records of a dataset is given (ADR-0256): the records with each cell judged for the reader's level, and what is masked in the
// dataset and why. The reader's level is the route's to judge (the ability and the whole read of the KG); the rule that leaves a column out is
// ingest.Dataset.ColumnMask, the one rule of the samples of a source, so no value of a column that is masked leaves this unit.

// MaskRedacted is the reason a value is not shown when the content of the record was taken out of the KG (REQ-238).
const MaskRedacted = "redacted_at_intake"

// RawField is one cell of a record as the reader may read it: the value is empty and the reason says why when it is masked.
type RawField struct {
	Name   string
	Masked bool
	Reason string
	Value  string
}

// RawRow is a record as the reader may read it. Earlier says the record was received with a declaration that is not the current one, so its cells have no
// names and none is shown; Removed says the content was taken out and every column is shown as masked.
type RawRow struct {
	Key     string
	Fate    string
	Earlier bool
	Removed bool
	Fields  []RawField
}

// RawMask is one column of the dataset: where it stands, how sensitive the declaration says it is ("open" when it says nothing) and why it is left out for
// this reader, or empty when it is shown.
type RawMask struct {
	Name        string
	Position    int
	Sensitivity string
	Reason      string
}

// RawView is a page of raw records for a reader, with the masks of the dataset.
type RawView struct {
	Rows    []RawRow
	Masks   []RawMask
	Total   int64
	Next    string
	HasNext bool
}

// RawView reads a page of the raw records of a dataset for a reader who reads up to the level. The errors are those of RawRecords.
func (s *Service) RawView(ctx context.Context, kg, source string, q RawRecordQuery, level model.Sensitivity) (RawView, error) {
	page, err := s.RawRecords(ctx, kg, source, q)
	if err != nil {
		return RawView{}, err
	}
	masks := make([]RawMask, len(page.Dataset.Columns))
	for i, col := range page.Dataset.Columns {
		sens := col.Sensitivity
		if sens == "" {
			sens = string(model.SensitivityOpen)
		}
		masks[i] = RawMask{Name: col.Name, Position: i + 1, Sensitivity: sens, Reason: page.Dataset.ColumnMask(col.Name, level)}
	}
	rows := make([]RawRow, 0, len(page.Records))
	for _, r := range page.Records {
		rows = append(rows, rawRow(masks, r))
	}
	return RawView{Rows: rows, Masks: masks, Total: page.Total, Next: page.Next, HasNext: page.HasNext}, nil
}

// rawRow judges the cells of a record by the masks of its dataset.
func rawRow(masks []RawMask, r ingest.StoredRaw) RawRow {
	row := RawRow{Key: KeyText(r.Key), Fate: r.Fate, Fields: []RawField{}}
	switch {
	case r.Cells == nil:
		row.Removed = true
		for _, m := range masks {
			row.Fields = append(row.Fields, RawField{Name: m.Name, Masked: true, Reason: MaskRedacted})
		}
	case !r.Current || len(r.Cells) != len(masks):
		row.Earlier = true
	default:
		for i, m := range masks {
			f := RawField{Name: m.Name, Masked: m.Reason != "", Reason: m.Reason}
			if !f.Masked {
				f.Value = r.Cells[i]
			}
			row.Fields = append(row.Fields, f)
		}
	}
	return row
}
