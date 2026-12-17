package ingest

import "github.com/ysk6506/praxium/backend/internal/kernel"

// The raw records of a dataset as the KG keeps them (ADR-0256): a page of them in the order of their keys, with the cells they were received with. A record
// is kept with a cell for each column of the declaration it was received with and the number of that declaration; a record whose cells were taken out
// (MaskRawRecords) has none. A reader names the cells by the columns of the declaration that is current, so a record of an earlier declaration shows no
// cell: the names of its columns are no longer known.

// MaxRawPage is the most records a page holds.
const MaxRawPage = 200

// Fates of a raw record: what the last run that saw it made of it.
const (
	FateUsed     = "used"
	FateProblem  = "problem"
	FateFiltered = "filtered"
	FateUnused   = "unused"
)

// StoredRaw is one raw record. Cells is nil when the content was taken out; Current says the record was received with the declaration that is current.
type StoredRaw struct {
	Key     string
	Fate    string
	Current bool
	Cells   []string
}

// RawRecordQuery picks a page: the dataset, how many, the key the page goes on after (empty for the first page) and whether to count the records.
type RawRecordQuery struct {
	Dataset string
	Limit   int
	After   string
	// HasAfter says After is given: a key may be empty text.
	HasAfter bool
	Count    bool
}

// Validate refuses a query that cannot be read.
func (q RawRecordQuery) Validate() error {
	if q.Dataset == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "raw records are read of a dataset")
	}
	if q.Limit < 1 || q.Limit > MaxRawPage {
		return kernel.Errorf(kernel.CodeInvalidValue, "raw records are read from 1 to %d at a time", MaxRawPage)
	}
	return nil
}

// RawRecordPage is a page of raw records. Total is -1 when it was not counted. Next is the key the next page goes on after, and HasNext says there is one.
// Attached is false for a source that is not put to the KG, or a dataset it does not have. Revision is the number of the declaration that is current.
type RawRecordPage struct {
	Records  []StoredRaw
	Total    int64
	Next     string
	HasNext  bool
	Attached bool
}
