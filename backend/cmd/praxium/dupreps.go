package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The representative records a decision keeps of the two objects of its pair (ADR-0266 decision 4). The server writes them when the document of the decisions is
// planned, which every write of it goes through: the route of a decision and the write of the item. An object keeps the records its row has, else the ones the row of
// the same pair has at the head, else those the KGs have of it now.

// setRepresentatives is given by the service of the runs, which owns the plans of the sources: a decision keeps records of its objects by the ids of their feeds.
func (o *dupDesk) setRepresentatives(f func(context.Context, graph.KGID, []string, int) (map[string][]ingest.ExceptionRecord, error)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.representatives = f
	o.mu.Unlock()
}

// recordsOf are the representative records of the objects, by object, of every KG: a decision means the same in each.
func (o *dupDesk) recordsOf(ctx context.Context, objects []string) (map[string][]duplicates.ExceptionRecord, error) {
	out := map[string][]duplicates.ExceptionRecord{}
	if o == nil || len(objects) == 0 {
		return out, nil
	}
	o.mu.Lock()
	read := o.representatives
	o.mu.Unlock()
	if read == nil {
		return out, nil
	}
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		return nil, err
	}
	for _, kg := range kgs {
		found, err := read(ctx, kg.ID, objects, duplicates.MaxRecordsPerObject)
		if err != nil {
			return nil, err
		}
		for object, records := range found {
			for _, r := range records {
				rec := duplicates.ExceptionRecord{Object: object, Feed: r.Feed, Hash: hex.EncodeToString(r.Hash[:])}
				if len(out[object]) < duplicates.MaxRecordsPerObject && !slices.Contains(out[object], rec) {
					out[object] = append(out[object], rec)
				}
			}
		}
	}
	return out, nil
}

// withRecords is the document of the decisions of the item name with the records of the objects of its rows that have none. A document that is not one of the
// exceptions is given back as it is, for the check to say what is wrong with it.
func (k kindsDesk) withRecords(ctx context.Context, name string, body json.RawMessage) (json.RawMessage, error) {
	if k.dups == nil {
		return body, nil
	}
	doc, problems := duplicates.ParseExceptions(body)
	problems = duplicates.Usable(problems)
	if len(problems) > 0 {
		return body, nil
	}
	held, err := k.headExceptions(ctx, name)
	if err != nil {
		return nil, err
	}
	added := keepRecords(&doc, held)
	found, err := k.dups.recordsOf(ctx, unrepresented(doc))
	if err != nil {
		return nil, err
	}
	for i := range doc.Rows {
		row := &doc.Rows[i]
		for _, object := range row.Pair {
			if !represented(*row, object) && len(found[object]) > 0 {
				row.Records, added = append(row.Records, found[object]...), true
			}
		}
	}
	if !added {
		return body, nil
	}
	return doc.Marshal()
}

// keepRecords gives the rows of the document the records the rows of the same pairs hold, and says whether a row got one.
func keepRecords(doc *duplicates.ExceptionsDoc, held duplicates.ExceptionsDoc) bool {
	added := false
	for i := range doc.Rows {
		row := &doc.Rows[i]
		if old, had := held.Row(row.Pair[0], row.Pair[1]); had {
			kept := duplicates.KeepRecords(row.Records, old.Records, row.Pair)
			added = added || len(kept) != len(row.Records)
			row.Records = kept
		}
	}
	return added
}

// unrepresented are the objects of the rows that have no record in their row, each once.
func unrepresented(doc duplicates.ExceptionsDoc) []string {
	var missing []string
	for _, row := range doc.Rows {
		for _, object := range row.Pair {
			if !represented(row, object) {
				missing = append(missing, object)
			}
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

// represented says whether the row holds a record of the object.
func represented(row duplicates.ExceptionRow, object string) bool {
	return slices.ContainsFunc(row.Records, func(r duplicates.ExceptionRecord) bool { return r.Object == object })
}

// headExceptions is the document of the item name at the head of the definitions; empty when there is none.
func (k kindsDesk) headExceptions(ctx context.Context, name string) (duplicates.ExceptionsDoc, error) {
	var none duplicates.ExceptionsDoc
	if k.dir == "" {
		return none, nil
	}
	st, err := openModelState(k.dir, true, k.d)
	if err != nil || !st.hasHead {
		return none, err
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return none, err
	}
	for _, it := range items {
		if it.Kind == definitions.KindIdentityExceptions && it.Name == name {
			doc, _ := duplicates.ParseExceptions(it.Body)
			return doc, nil
		}
	}
	return none, nil
}
