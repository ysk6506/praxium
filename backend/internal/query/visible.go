package query

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// Visible says which of the objects the filter lets the caller read in the KG as it is now: those that are there and that some grant of the caller covers
// by their type and by the values of their scope keys (access-control.md 5-4). An object that is not there (retired, or never made) is left out. The
// answer is in the order the ids are given. It is how the events of the objects that changed are cut for a caller (ADR-0227): the same judgement that every
// read of an object makes (ADR-0213).
func (e *Engine) Visible(ctx context.Context, kg string, f ReadFilter, ids []graph.ObjectID) ([]graph.ObjectID, error) {
	r, err := e.open(ctx, Common{KG: kg}, "visible", f)
	if err != nil {
		return nil, err
	}
	out := make([]graph.ObjectID, 0, len(ids))
	for _, id := range ids {
		v, err := e.object(ctx, r, id)
		if err != nil {
			return nil, err
		}
		if v.ok && v.dec.Visible {
			out = append(out, id)
		}
	}
	return out, nil
}
