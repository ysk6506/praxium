package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The saved queries and the edge definitions in the definition store of the data folder (ADR-0195, REQ-592, REQ-600). The saved queries read the store through
// savedquery.Definitions; this is that, over the same files the commands and the definition items use. A read takes no lock. A put takes the lock of the folder for
// its own length and makes the change one new set by a one-shot proposal, whose merge checks the whole set again (the documents of the two kinds as well).

// queryDefs is savedquery.Definitions over the data folder.
type queryDefs struct {
	desk *itemsDesk
	// mu keeps two puts of this server from meeting at the lock of the folder.
	mu sync.Mutex
}

var _ savedquery.Definitions = (*queryDefs)(nil)

func newQueryDefs(dir string, w wiring, f *following) *queryDefs {
	return &queryDefs{desk: newItemsDesk(dir, w, f)}
}

// queryKind says whether the desk keeps the items of the kind: the saved queries and the edge definitions. An objective of the observability (ADR-0203) is not
// one: this desk stores a change under the one-shot approval of its author, and an objective is stored by a change that another party approves.
func queryKind(kind string) bool {
	return kind == definitions.KindSavedQuery || kind == definitions.KindEdgeDefinition
}

func prefixOf(kind string) string {
	if kind == definitions.KindEdgeDefinition {
		return definitions.EdgeItemPrefix
	}
	return definitions.SavedQueryItemPrefix
}

// Items implements savedquery.Definitions: the items of the kind on the head, by name, with who made and who last changed each.
func (q *queryDefs) Items(ctx context.Context, kind string) ([]savedquery.DefItem, error) {
	st, items, err := q.desk.head(ctx)
	if err != nil || st == nil || !st.hasHead {
		return nil, err
	}
	var out []savedquery.DefItem
	for _, it := range items {
		if it.Kind != kind {
			continue
		}
		di := savedquery.DefItem{ItemID: it.ItemID, Name: it.Name, RevNo: it.RevNo, ContentHash: it.ContentHash, Body: it.Body}
		revs, err := st.svc.ItemHistory(ctx, it.ItemID)
		if err != nil {
			return nil, err
		}
		sort.Slice(revs, func(i, j int) bool { return revs[i].RevNo < revs[j].RevNo })
		if len(revs) > 0 {
			di.CreatedBy, di.CreatedAt = revs[0].CreatedBy, revs[0].CreatedAt
			for _, r := range revs {
				if r.RevNo == it.RevNo {
					di.UpdatedBy, di.UpdatedAt = r.CreatedBy, r.CreatedAt
				}
			}
		}
		out = append(out, di)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Put implements savedquery.Definitions: the changes become one new set. A put over an item that is there when it must be new, or over a revision that is not
// the head's, is refused before anything is written.
func (q *queryDefs) Put(ctx context.Context, in []savedquery.DefChange, actor, message string) (map[string]savedquery.DefItem, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	st, unlock, err := q.desk.lockedState()
	if err != nil {
		var busy *httpapi.ItemsBusy
		if errors.As(err, &busy) {
			return nil, fmt.Errorf("%w: %s", errBusy, busy.Reason)
		}
		return nil, err
	}
	defer unlock()
	_, items, err := headWithItems(ctx, st.svc)
	if err != nil {
		return nil, err
	}
	changes, err := queryChanges(in, items)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return map[string]savedquery.DefItem{}, nil
	}
	res, err := proposeOnce(ctx, st, q.desk.d.clock, oneShot{command: "saved-queries save", origin: definitions.OriginChange, actor: definitions.Actor{ID: actor},
		message: message, changes: changes, check: setCheck{st: st}})
	if err != nil {
		return nil, fmt.Errorf("the change was not stored: %w", err)
	}
	if res.changed && q.desk.follow != nil {
		q.desk.follow(ctx)
	}
	return q.stored(ctx, st, res.set.No, changes)
}

// queryChanges makes the definition changes of the puts, after the checks against the items that are there: a put over an item that must be new, or over another
// revision than the head's, is refused, and the removal of what is not there is dropped.
func queryChanges(in []savedquery.DefChange, items []definitions.ResolvedItem) ([]definitions.Change, error) {
	have := make(map[string]definitions.ResolvedItem, len(items))
	for _, it := range items {
		have[it.ItemID] = it
	}
	var changes []definitions.Change
	for _, c := range in {
		if !queryKind(c.Kind) {
			return nil, fmt.Errorf("the kind %q is not one of the saved queries and the edge definitions", c.Kind)
		}
		id := prefixOf(c.Kind) + c.Name
		cur, there := have[id]
		switch {
		case c.MustBeNew && there:
			return nil, savedquery.ErrItemExists
		case c.IfRev != 0 && (!there || cur.RevNo != c.IfRev):
			return nil, savedquery.ErrItemStale
		case c.Remove && !there:
			continue
		}
		changes = append(changes, definitions.Change{ItemID: id, Kind: c.Kind, Name: c.Name, SchemaVersion: 1, Body: c.Body, Remove: c.Remove})
	}
	return changes, nil
}

// stored reads back, from the new set, the items that the changes put, by name.
func (q *queryDefs) stored(ctx context.Context, st *modelState, setNo int64, changes []definitions.Change) (map[string]savedquery.DefItem, error) {
	now, err := st.svc.SetItems(ctx, setNo)
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{}
	for _, c := range changes {
		if !c.Remove {
			asked[c.ItemID] = true
		}
	}
	out := map[string]savedquery.DefItem{}
	for _, it := range now {
		if !asked[it.ItemID] {
			continue
		}
		di := savedquery.DefItem{ItemID: it.ItemID, Name: it.Name, RevNo: it.RevNo, ContentHash: it.ContentHash, Body: it.Body}
		if revs, err := st.svc.ItemHistory(ctx, it.ItemID); err == nil && len(revs) > 0 {
			sort.Slice(revs, func(i, j int) bool { return revs[i].RevNo < revs[j].RevNo })
			di.CreatedBy, di.CreatedAt = revs[0].CreatedBy, revs[0].CreatedAt
			last := revs[len(revs)-1]
			di.UpdatedBy, di.UpdatedAt = last.CreatedBy, last.CreatedAt
		}
		out[it.Name] = di
	}
	return out, nil
}

// errBusy is a definition store that another praxium holds now.
var errBusy = errors.New("the definition store is in use by another praxium command; try again in a moment")

// queryDefsFor is the definition store the saved queries and the edge definitions are items of: that of the data folder, also when the folder is new and holds no
// definitions yet (ADR-0195, ADR-0208). Without a data folder they are in the table alone and nil is the answer. A new folder must not be told apart: a query saved
// in the first hour of an install would skip the proposal, the risk grade and the approval that every other save has.
func queryDefsFor(dir string, d wiring, f *following) savedquery.Definitions {
	if dir == "" {
		return nil
	}
	return newQueryDefs(dir, d, f)
}
