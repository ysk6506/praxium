package query

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// MaxBatchGet is how many objects one batch-get reads at most (REQ-1306, ADR-0223).
const MaxBatchGet = 100

// BatchGetInput is the input of batch-get: get for many objects at once, each by its id, with the include list get has.
type BatchGetInput struct {
	Common
	ObjectIDs []string
	Include   []string
}

// BatchGetData is the body of the answer of batch-get: the objects the caller may read, in the order of the ids asked (an id asked twice is given once),
// and the ids that are none of these: an id that names no object, one that is retired at the read point without a merge, and one that is hidden from the caller look alike.
// The old id of an object that was merged into another is answered as get answers it: with the survivor, which says it was asked by the old id (ResolvedFrom),
// when the caller may read the survivor; there is an item for each id asked, so the survivor is there twice when its own id is asked too.
type BatchGetData struct {
	Items    []GetData `json:"items"`
	NotFound []string  `json:"not_found"`
}

// CheckBatchGet refuses an input with no id, with more than MaxBatchGet, or with an id that is empty; it gives the ids once each, in the order asked.
func CheckBatchGet(in BatchGetInput) ([]string, error) {
	if len(in.ObjectIDs) == 0 {
		return nil, inputf("object_ids", "give the ids of the objects to read")
	}
	if len(in.ObjectIDs) > MaxBatchGet {
		return nil, inputf("object_ids", "batch-get reads at most %d objects, not %d", MaxBatchGet, len(in.ObjectIDs))
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range in.ObjectIDs {
		if id == "" {
			return nil, inputf("object_ids", "an id is empty")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// BatchGet answers batch-get: every object of the ids that the caller may read, as get gives it, from one state of the KG.
func (e *Engine) BatchGet(ctx context.Context, in BatchGetInput, f ReadFilter) (Answer[BatchGetData], error) {
	var zero Answer[BatchGetData]
	ids, err := CheckBatchGet(in)
	if err != nil {
		return zero, err
	}
	inc, err := parseInclude(in.Include)
	if err != nil {
		return zero, err
	}
	r, err := e.open(ctx, in.Common, "batch-get", f)
	if err != nil {
		return zero, err
	}
	data := BatchGetData{Items: []GetData{}, NotFound: []string{}}
	for _, text := range ids {
		id, err := kernel.ParseID[graph.ObjectKind](text)
		if err != nil {
			data.NotFound = append(data.NotFound, text)
			continue
		}
		v, asked, err := e.objectOrSurvivor(ctx, r, id)
		if err != nil {
			return zero, err
		}
		if !v.ok || !v.dec.Visible {
			data.NotFound = append(data.NotFound, text)
			continue
		}
		one, err := e.objectData(ctx, r, inc, v)
		if err != nil {
			return zero, err
		}
		one.ResolvedFrom = asked
		data.Items = append(data.Items, one)
	}
	env, err := e.envelope(ctx, r, ResultComplete{Total: len(data.Items), Returned: len(data.Items)})
	if err != nil {
		return zero, err
	}
	return Answer[BatchGetData]{Meta: env, Data: data}, nil
}
