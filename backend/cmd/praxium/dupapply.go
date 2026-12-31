package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The part of the server that gives the job of the decisions (dupcompute.go) what the definitions say: the rows of the exceptions at the head.

// dupHead reads the head of the definitions of the data folder.
type dupHead struct {
	dir string
	d   deps
	reg func() *model.Registry
}

// Rows are the rows of every item of the exceptions of the head, and the number of the head; 0 when there is none.
func (h *dupHead) Rows(ctx context.Context) (int, []duplicates.Decision, error) {
	st, err := openModelState(h.dir, true, h.d)
	if err != nil || !st.hasHead {
		return 0, nil, err
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return 0, nil, err
	}
	return int(st.head.No), h.rowsOf(items, int(st.head.No)), nil
}

// rowsOf are the rows of the items of the exceptions, each with the type it is about; an item whose type the model does not have has no rows to apply.
func (h *dupHead) rowsOf(items []definitions.ResolvedItem, set int) []duplicates.Decision {
	reg := h.reg()
	var out []duplicates.Decision
	for _, it := range items {
		if it.Kind != definitions.KindIdentityExceptions {
			continue
		}
		doc, problems := duplicates.ParseExceptions(it.Body)
		ot, ok := reg.ObjectTypeByName(doc.Type)
		if len(duplicates.Usable(problems)) > 0 || !ok {
			continue
		}
		for _, row := range doc.Rows {
			out = append(out, duplicates.Decision{TypeID: ot.ID.String(), TypeName: ot.Name, Set: set, Row: row})
		}
	}
	return out
}
