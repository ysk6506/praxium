package kgread

import (
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"slices"
)

// The document of the exceptions of a type as a decision edits it (ADR-0242 decisions 3 and 5). The routes of the decisions work on bytes and pairs and never on the document, so that
// what the document holds stays with the kind.

// DecisionEdit is the document a decision makes of the item of its type.
type DecisionEdit struct {
	// Body is the document with the row of the decision put in it.
	Body []byte
	// Unchanged says the item has the row as it is, with the same verdict and survivor, so there is nothing to propose.
	Unchanged bool
}

// EditExceptions puts the row of a decision into the item of its type: cur is the body of the item at the head (exists says there is one). A row that replaces another keeps the
// keys and the records the other had of an object the decision could read none of.
func EditExceptions(cur []byte, exists bool, draft DuplicateDraft) (DecisionEdit, error) {
	doc := duplicates.ExceptionsDoc{Type: draft.TypeName}
	if exists {
		if doc, _ = duplicates.ParseExceptions(cur); doc.Type == "" {
			doc.Type = draft.TypeName
		}
	}
	row := draft.Row
	held, had := doc.Row(row.Pair[0], row.Pair[1])
	switch {
	case had && held.Verdict == duplicates.VerdictSame && row.Verdict == duplicates.VerdictDifferent:
		row.Keys = duplicates.RevertKeys(row.Keys, held.Keys, row.Pair)
		row.Records = duplicates.KeepRecords(held.Records, row.Records, row.Pair)
	case had:
		row.Keys = duplicates.KeepKeys(row.Keys, held.Keys, row.Pair)
		row.Records = duplicates.KeepRecords(row.Records, held.Records, row.Pair)
	}
	raw, err := doc.With(row).Marshal()
	if err != nil {
		return DecisionEdit{}, err
	}
	return DecisionEdit{Body: raw, Unchanged: had && held.Verdict == row.Verdict && held.Survivor == row.Survivor && sameAssignments(held, row)}, nil
}

// SamePairs are the pairs of the rows decided to be the same that a document adds or changes against its base (nil for an item that is new), with the name of its type.
func SamePairs(base, body []byte) (typeName string, pairs [][]string) {
	typeName, rows := SameRows(base, body)
	for _, row := range rows {
		pairs = append(pairs, row.Pair)
	}
	return typeName, pairs
}

// SameRows are the rows decided to be the same that a document adds or changes against its base, with the name of its type: the rows an approver of the document is
// judged by (the pair, and the candidate the row was drawn from, which says which KG it is about).
func SameRows(base, body []byte) (typeName string, rows []duplicates.ExceptionRow) {
	doc, _ := duplicates.ParseExceptions(body)
	return doc.Type, duplicates.ChangedSameRows(base, body)
}

// sameAssignments says two rows give the same key lines to the same objects.
func sameAssignments(a, b duplicates.ExceptionRow) bool {
	x, y := duplicates.ExceptionsDoc{Rows: []duplicates.ExceptionRow{a}}.Normalize().Rows[0], duplicates.ExceptionsDoc{Rows: []duplicates.ExceptionRow{b}}.Normalize().Rows[0]
	return slices.Equal(x.KeyAssignments, y.KeyAssignments)
}
