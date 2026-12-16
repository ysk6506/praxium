package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The old id of an object that was merged into another (ADR-0242 decision 4, kg-model 10.4) is read as the survivor by every read that takes an object id: get,
// batch-get, neighbors and the reachable set, whichever reader the server has (the snapshots of the store resolve for themselves what the engine of the snapshots
// reads; the statements over the query schema have no old ids to look up). The read is asked first, as it was before: only an id that no object has is looked
// up in the identity history, and the survivor is then read through the same reader as the same caller, so what the caller may not read stays not found and
// nothing of the survivor is said. The answer says the id that was asked (resolved_from).

// survivorsOf gives, for each of the ids asked, the id of the object it stands for now by the merges of the history, for those the history has a merge of.
// A read of a sealed version has no change number to cut the history at, and a server that keeps no history resolves none: the ids stay not found.
func (s *Service) survivorsOf(ctx context.Context, req Request, c query.Common, asked []string) map[string]string {
	book, ok := s.Duplicates.(IdentityEventBook)
	if !ok || s.KGs == nil || len(asked) == 0 || c.KGVersionID != "" {
		return nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return nil
	}
	events, err := book.IdentityEvents(ctx, kg)
	if err != nil {
		return nil
	}
	if c.ChangeSeq != nil { // an id is read as it was known at the change number asked
		events = eventsThrough(events, *c.ChangeSeq)
	}
	out := map[string]string{}
	for _, text := range asked {
		id, err := kernel.ParseID[graph.ObjectKind](text)
		if err != nil {
			continue
		}
		if into, found := query.MergedInto(events, id); found {
			out[text] = into.String()
		}
	}
	return out
}

func eventsThrough(events []graph.IdentityEvent, seq int64) []graph.IdentityEvent {
	var out []graph.IdentityEvent
	for _, ev := range events {
		if ev.Seq <= seq {
			out = append(out, ev)
		}
	}
	return out
}

// askedID is the object id of a read that found no object: the request, the common part of the question and the id.
type askedID struct {
	req    Request
	common query.Common
	id     string
}

// askAgainBySurvivor asks again with the survivor when first says that no object has the id asked and the history merged it into another. When the survivor cannot be
// read either, the first error stays the answer, so that it does not tell that there is a survivor.
func askAgainBySurvivor[A any](ctx context.Context, s *Service, q askedID, first error, ask func(survivor string) (A, error)) (a A, from string, err error) {
	asked := q.id
	if asked == "" || kernel.CodeOf(first) != query.CodeObjectNotFound {
		return a, "", first
	}
	into := s.survivorsOf(ctx, q.req, q.common, []string{asked})[asked]
	if into == "" {
		return a, "", first
	}
	got, err := ask(into)
	if err != nil {
		return a, "", first
	}
	return got, asked, nil
}

// getResolving is get of the reader, and of the survivor when the id is the old id of a merged object.
func (s *Service) getResolving(ctx context.Context, req Request, rd Reader, who Who, in query.GetInput) (query.Answer[query.GetData], error) {
	ans, err := rd.Get(ctx, who, in)
	if err == nil {
		return ans, nil
	}
	ans, from, err := askAgainBySurvivor(ctx, s, askedID{req, in.Common, in.ObjectID}, err, func(id string) (query.Answer[query.GetData], error) {
		next := in
		next.ObjectID = id
		return rd.Get(ctx, who, next)
	})
	ans.Data.ResolvedFrom = from
	return ans, err
}

// neighborsResolving is neighbors of the reader, and of the survivor when the id is the old id of a merged object.
func (s *Service) neighborsResolving(ctx context.Context, req Request, rd Reader, who Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	ans, err := rd.Neighbors(ctx, who, in)
	if err == nil {
		return ans, nil
	}
	ans, from, err := askAgainBySurvivor(ctx, s, askedID{req, in.Common, in.ObjectID}, err, func(id string) (query.Answer[query.NeighborsData], error) {
		next := in
		next.ObjectID = id
		return rd.Neighbors(ctx, who, next)
	})
	ans.Data.ResolvedFrom = from
	return ans, err
}

// reachResolving is the reachable set of the reader, and of the survivor when the id is the old id of a merged object.
func (s *Service) reachResolving(ctx context.Context, req Request, rd Reader, who Who, in query.ReachInput) (query.Answer[query.ReachData], error) {
	ans, err := rd.Reach(ctx, who, in)
	if err == nil {
		return ans, nil
	}
	ans, from, err := askAgainBySurvivor(ctx, s, askedID{req, in.Common, in.ObjectID}, err, func(id string) (query.Answer[query.ReachData], error) {
		next := in
		next.ObjectID = id
		return rd.Reach(ctx, who, next)
	})
	ans.Data.ResolvedFrom = from
	return ans, err
}

// batchGetResolving is batch-get of the reader with the ids that were not found read again as the survivors of the merges. The survivors are read at the change
// number of the first answer, so that all the items are of one state of the KG. There is an item for each id asked, in the order asked, each as get gives it: the
// one of an old id says so (resolved_from). An id whose survivor the caller may not read stays among those not found.
func (s *Service) batchGetResolving(ctx context.Context, req Request, rd Reader, who Who, in query.BatchGetInput, ans query.Answer[query.BatchGetData]) (query.Answer[query.BatchGetData], error) {
	lost := s.survivorsOf(ctx, req, in.Common, ans.Data.NotFound)
	if len(lost) == 0 {
		return ans, nil
	}
	var survivors []string
	seen := map[string]bool{}
	for _, id := range ans.Data.NotFound {
		if into, ok := lost[id]; ok && !seen[into] {
			seen[into] = true
			survivors = append(survivors, into)
		}
	}
	next := in
	next.ObjectIDs = survivors
	seq := ans.Meta.AsOf.ChangeSeq
	next.ChangeSeq, next.KGVersionID = &seq, ""
	second, err := askBatch(ctx, rd, who, next)
	if err != nil {
		return ans, err
	}
	return joinResolved(in, ans, second, lost), nil
}

// askBatch asks batch-get of a reader that has the read of many objects, or one get for each id of one that has not.
func askBatch(ctx context.Context, rd Reader, who Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	if br, ok := rd.(BatchReader); ok {
		return br.BatchGet(ctx, who, in)
	}
	return batchByGet(ctx, rd, who, in)
}

// joinResolved puts the items of the survivors in the answer at the places of the ids asked.
func joinResolved(in query.BatchGetInput, first, second query.Answer[query.BatchGetData], lost map[string]string) query.Answer[query.BatchGetData] {
	own := map[string]query.GetData{} // the item of each id asked, by the id asked
	for _, it := range first.Data.Items {
		asked := it.Object.ObjectID
		if it.ResolvedFrom != "" {
			asked = it.ResolvedFrom
		}
		own[asked] = it
	}
	of := map[string]query.GetData{} // the item of each survivor
	for _, it := range second.Data.Items {
		of[it.Object.ObjectID] = it
	}
	ids, _ := query.CheckBatchGet(in)
	out := first
	out.Data = query.BatchGetData{Items: []query.GetData{}, NotFound: []string{}}
	for _, id := range ids {
		it, ok := own[id]
		if !ok {
			if into, has := lost[id]; has {
				it, ok = of[into]
				it.ResolvedFrom = id
			}
		}
		if ok {
			out.Data.Items = append(out.Data.Items, it)
		} else {
			out.Data.NotFound = append(out.Data.NotFound, id)
		}
	}
	out.Meta.ResultComplete = query.ResultComplete{Total: len(out.Data.Items), Returned: len(out.Data.Items)}
	return out
}
