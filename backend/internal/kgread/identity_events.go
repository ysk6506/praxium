package kgread

import (
	"context"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The identity history of a KG as a caller reads it (ADR-0242 decision 4, kg-model 10.4): the merges, splits and revivals of objects. An event is seen by a caller who reads
// both of its objects, as a candidate is. The history is never rewound; a merge that was a mistake is split by a decision of different, which the revert asks for.

// IdentityEventBook gives the identity history of a KG.
type IdentityEventBook interface {
	IdentityEvents(ctx context.Context, kg graph.KGID) ([]graph.IdentityEvent, error)
}

// IdentityEventItem is an event with the objects of it as the caller reads them (the absorbed one first).
type IdentityEventItem struct {
	ID       string
	Event    graph.IdentityEvent
	TypeName string
	Objects  [2]*query.GetData
	// Reverted says a later split of the absorbed object is in the history, so there is nothing to revert.
	Reverted bool
	// KeyLines are the key lines of the merge, each with the object the split gives it to (the read of one event of a merge that can be reverted).
	KeyLines []duplicates.KeyLine
	// ForParentMerge says the merge is the one of two children that the merge of their parents made (ADR-0265): no decision is about the two.
	ForParentMerge bool
}

// IdentityEventCauses is what a book of the history also gives: of the merges at the change numbers, the ones a merge of parents made.
type IdentityEventCauses interface {
	MergeCauses(ctx context.Context, kg graph.KGID, seqs []int64) (map[int64]string, error)
}

// IdentityEventListInput is a list of events: the filters and where the page before it ended (the id of the last event).
type IdentityEventListInput struct {
	Kind, ObjectID, After string
	Limit                 int
}

// IdentityEventListData is a page of events; Next is the id to go on after, empty at the end.
type IdentityEventListData struct {
	Items []IdentityEventItem
	Next  string
}

// ReadyIdentityEvents says whether the server gives the history; without it the routes answer server.unavailable.
func (s *Service) ReadyIdentityEvents() (IdentityEventBook, *Problem) {
	b, ok := s.Duplicates.(IdentityEventBook)
	if !ok || s.KGs == nil {
		return nil, &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "identity_events_not_served"}}
	}
	return b, nil
}

type numbered struct {
	id string
	ev graph.IdentityEvent
}

// eventIDs gives the events their ids: ie-<change number>-<place among the events of that change number>.
func eventIDs(events []graph.IdentityEvent) []numbered {
	out := make([]numbered, 0, len(events))
	place, last := 0, int64(-1)
	for _, e := range events {
		if e.Seq != last {
			place, last = 0, e.Seq
		}
		out = append(out, numbered{id: fmt.Sprintf("ie-%d-%d", e.Seq, place), ev: e})
		place++
	}
	return out
}

// IdentityEventList lists the events the caller reads both objects of, the newest first.
func (s *Service) IdentityEventList(ctx context.Context, req Request, in IdentityEventListInput) (Result[IdentityEventListData], *Problem) {
	var zero Result[IdentityEventListData]
	book, p := s.ReadyIdentityEvents()
	if p != nil {
		return zero, p
	}
	all, p := s.eventsOf(ctx, req, book)
	if p != nil {
		return zero, p
	}
	list := filterEvents(all, in)
	data := IdentityEventListData{}
	limit := min(max(in.Limit, 1), MaxDuplicatePage)
	var reads Result[IdentityEventListData]
	for i := 0; i < len(list) && len(data.Items) <= limit; i += duplicateChunk {
		chunk := list[i:min(i+duplicateChunk, len(list))]
		items, meta, p := s.readEvents(ctx, req, chunk, all)
		if p != nil {
			return zero, p
		}
		if reads.Meta == nil {
			reads.Meta = meta
		}
		data.Items = append(data.Items, items...)
	}
	if len(data.Items) > limit {
		data.Items, data.Next = data.Items[:limit], data.Items[limit-1].ID
	}
	if reads.Meta == nil {
		reads.Meta = map[string]any{}
	}
	return Result[IdentityEventListData]{Data: data, Meta: reads.Meta, Count: len(data.Items)}, nil
}

// eventsOf reads the history, newest first.
func (s *Service) eventsOf(ctx context.Context, req Request, book IdentityEventBook) ([]numbered, *Problem) {
	if _, p := s.seen(ctx, req.Subject, req.KG); p != nil {
		return nil, p
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return nil, p
	}
	events, err := book.IdentityEvents(ctx, kg)
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	out := eventIDs(events)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// filterEvents keeps the events of the kind and of the object, after the event of the cursor.
func filterEvents(all []numbered, in IdentityEventListInput) []numbered {
	var out []numbered
	skipping := in.After != ""
	for _, n := range all {
		if skipping {
			skipping = n.id != in.After
			continue
		}
		if in.Kind != "" && string(n.ev.Kind) != in.Kind {
			continue
		}
		if in.ObjectID != "" && n.ev.Retired.String() != in.ObjectID && n.ev.Into.String() != in.ObjectID {
			continue
		}
		out = append(out, n)
	}
	return out
}

// readEvents reads the objects of the events as the caller does and keeps the events it reads both of. The absorbed object of a merge is read as it stood before the merge, since
// it is not live now.
func (s *Service) readEvents(ctx context.Context, req Request, chunk, all []numbered) ([]IdentityEventItem, map[string]any, *Problem) {
	cands := make([]duplicates.Candidate, 0, len(chunk))
	for _, n := range chunk {
		cands = append(cands, duplicates.Candidate{A: n.ev.Retired, B: n.ev.Into})
	}
	views, meta, _, p := s.readDuplicateObjects(ctx, req, cands, []string{query.IncludeLinkCounts})
	if p != nil {
		return nil, nil, p
	}
	whole, p := s.WholeKG(ctx, req)
	if p != nil {
		return nil, nil, p
	}
	var out []IdentityEventItem
	for _, n := range chunk {
		a, b := s.readEnds(ctx, req, n, all, views)
		if !whole && (a == nil || b == nil) {
			continue
		}
		it := IdentityEventItem{ID: n.id, Event: n.ev, Objects: [2]*query.GetData{a, b}, Reverted: revertedBy(n, all)}
		if a != nil {
			it.TypeName = a.Object.ObjectType
		} else if b != nil {
			it.TypeName = b.Object.ObjectType
		}
		out = append(out, it)
	}
	if p := s.eventCauses(ctx, req, out); p != nil {
		return nil, nil, p
	}
	return out, meta, nil
}

// eventCauses marks the merges that a merge of parents made.
func (s *Service) eventCauses(ctx context.Context, req Request, items []IdentityEventItem) *Problem {
	book, ok := s.Duplicates.(IdentityEventCauses)
	if !ok || len(items) == 0 {
		return nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return p
	}
	seqs := make([]int64, len(items))
	for i, it := range items {
		seqs[i] = it.Event.Seq
	}
	causes, err := book.MergeCauses(ctx, kg, seqs)
	if err != nil {
		return s.Refuse(req, err)
	}
	for i := range items {
		items[i].ForParentMerge = items[i].Event.Kind == graph.EventMerge && (items[i].Event.Cause == graph.MergeCauseParent || causes[items[i].Event.Seq] != "")
	}
	return nil
}

// readEnds are the two objects of an event as the caller reads them: the absorbed object of a merge as it stood before the merge, and the survivor, when it went into another
// object since, as it stood before that merge.
func (s *Service) readEnds(ctx context.Context, req Request, n numbered, all []numbered, views map[string]*query.GetData) (a, b *query.GetData) {
	a, b = views[n.ev.Retired.String()], views[n.ev.Into.String()]
	if n.ev.Kind != graph.EventMerge {
		if b == nil {
			b = s.readBeforeMerged(ctx, req, n, all)
		}
		return a, b
	}
	if a == nil {
		a = s.readBefore(ctx, req, n.ev)
	}
	if b == nil {
		if outer, ok := outerMerge(n, all); ok {
			b = s.readBefore(ctx, req, outer.ev)
		}
	}
	return a, b
}

// readBeforeMerged reads the object a split gave the absorbed object back from when it is not live, because it went into another object before the split: as it stood before
// that merge.
func (s *Service) readBeforeMerged(ctx context.Context, req Request, n numbered, all []numbered) *query.GetData {
	var found numbered
	ok := false
	for _, o := range all {
		if o.ev.Kind == graph.EventMerge && o.ev.Retired == n.ev.Into && o.ev.Seq < n.ev.Seq && (!ok || o.ev.Seq > found.ev.Seq) {
			found, ok = o, true
		}
	}
	if !ok {
		return nil
	}
	return s.readBefore(ctx, req, found.ev)
}

// outerMerge is the merge that took the survivor of a merge into another object after it, when nobody has split that one.
func outerMerge(n numbered, all []numbered) (numbered, bool) {
	var found numbered
	ok := false
	for _, o := range all {
		if o.ev.Kind == graph.EventMerge && o.ev.Retired == n.ev.Into && o.ev.Seq > n.ev.Seq && !revertedBy(o, all) && (!ok || o.ev.Seq < found.ev.Seq) {
			found, ok = o, true
		}
	}
	return found, ok
}

// readBefore reads the absorbed object of a merge as the caller reads it at the change before the merge; nil when the caller does not read it or that change is not readable.
func (s *Service) readBefore(ctx context.Context, req Request, ev graph.IdentityEvent) *query.GetData {
	if ev.Seq < 2 {
		return nil
	}
	before := ev.Seq - 1
	res, p := s.BatchGetExact(ctx, req, query.BatchGetInput{Common: query.Common{KG: req.KG, ChangeSeq: &before}, ObjectIDs: []string{ev.Retired.String()}, Include: []string{query.IncludeLinkCounts}})
	if p != nil || len(res.Data.Items) != 1 {
		return nil
	}
	return &res.Data.Items[0]
}

// revertedBy says a split of the absorbed object came after the merge.
func revertedBy(n numbered, all []numbered) bool {
	if n.ev.Kind != graph.EventMerge {
		return false
	}
	for _, o := range all {
		if o.ev.Kind == graph.EventSplit && o.ev.Retired == n.ev.Retired && o.ev.Seq > n.ev.Seq {
			return true
		}
	}
	return false
}

// IdentityEventGet reads one event as the caller reads it. An event that is not there and one with an object the caller cannot read answer the same.
func (s *Service) IdentityEventGet(ctx context.Context, req Request, id string) (Result[IdentityEventItem], *Problem) {
	var zero Result[IdentityEventItem]
	book, p := s.ReadyIdentityEvents()
	if p != nil {
		return zero, p
	}
	all, p := s.eventsOf(ctx, req, book)
	if p != nil {
		return zero, p
	}
	for _, n := range all {
		if n.id != id {
			continue
		}
		items, meta, p := s.readEvents(ctx, req, []numbered{n}, all)
		if p != nil {
			return zero, p
		}
		if len(items) == 1 {
			if items[0].Event.Kind == graph.EventMerge && !items[0].Reverted {
				var lp *Problem
				if items[0].KeyLines, lp = s.eventKeyLines(ctx, req, items[0].Event); lp != nil {
					return zero, lp
				}
			}
			return Result[IdentityEventItem]{Data: items[0], Meta: meta, Count: 1}, nil
		}
	}
	return zero, NotFound("identity_event", id)
}

// IdentityEventView is the JSON of an event. The link map is told in full only in the read of one event; the list says how many links moved.
func (s *Service) IdentityEventView(it IdentityEventItem, full bool) map[string]any {
	moved := make([]map[string]any, 0, len(it.Event.LinkMap))
	if full {
		for _, m := range it.Event.LinkMap {
			moved = append(moved, map[string]any{"old_link_id": m.Old.String(), "new_link_id": m.New.String()})
		}
	}
	retired, into := duplicateObject(it.Event.Retired.String(), it.Objects[0], ""), duplicateObject(it.Event.Into.String(), it.Objects[1], "")
	out := map[string]any{"event_id": it.ID, "kind": string(it.Event.Kind), "change_seq": it.Event.Seq, "object_type": it.TypeName, "retired": retired, "into": into,
		"links_moved": len(it.Event.LinkMap), "revertible": it.Event.Kind == graph.EventMerge && !it.Reverted}
	if it.ForParentMerge {
		out["cause"] = "parent_merge"
	}
	if full {
		out["link_map"] = moved
		if len(it.KeyLines) > 0 {
			out["key_lines"] = it.KeyLines
		}
	}
	return out
}

// eventKeyLines are the key lines of the merge an event tells of; none when the book of the decisions cannot tell them.
func (s *Service) eventKeyLines(ctx context.Context, req Request, ev graph.IdentityEvent) ([]duplicates.KeyLine, *Problem) {
	sc, ok := s.Duplicates.(DuplicateSplitScout)
	if !ok {
		return nil, nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return nil, p
	}
	lines, err := sc.MergeKeyLines(ctx, kg, ev.Retired.String(), ev.Into.String())
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	return lines, nil
}

// IdentityRevertDraft makes the row that turns the pair of a merge into different: the proposal of it is what a revert is. The event must be a merge nobody has split, and
// the caller reads both objects.
func (s *Service) IdentityRevertDraft(ctx context.Context, req Request, id, reason string, assign []DuplicateKeyAssignment) (Result[DuplicateDraft], *Problem) {
	var zero Result[DuplicateDraft]
	got, p := s.IdentityEventGet(ctx, req, id)
	if p != nil {
		return zero, p
	}
	it := got.Data
	if it.Event.Kind != graph.EventMerge || it.Reverted {
		return zero, &Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"resource": "identity_event", "id": id, "reason": "not_a_merge_to_revert"}}
	}
	t, ok := s.Registry.ObjectTypeByName(it.TypeName)
	if !ok || it.Objects[1] == nil {
		return zero, s.revertRefused(ctx, req, id, it)
	}
	a, b := duplicates.Pair(it.Event.Retired, it.Event.Into)
	c := duplicates.Candidate{ID: duplicates.CandidateID(t.ID.String(), a, b), Type: t.ID.String(), A: a, B: b, Verdict: duplicates.VerdictDecided, State: duplicates.StateDecided}
	cand := DuplicateItem{Candidate: c, TypeName: it.TypeName, Objects: [2]*query.GetData{it.Objects[1], it.Objects[0]}}
	if c.A == it.Event.Retired {
		cand.Objects = it.Objects
	}
	row := Result[DuplicateItem]{Data: cand, Meta: got.Meta, Reads: got.Reads, Count: 1}
	return s.draftOf(ctx, req, row, DuplicateDecision{Verdict: duplicates.VerdictDifferent, Reason: strings.TrimSpace(reason), KeyAssignments: assign}, false)
}

// revertRefused says why a merge cannot be reverted: when its survivor went into another object since, and its survivor cannot be read, the merge that has to be
// reverted first is named by its event id; otherwise an object of the pair is gone.
func (s *Service) revertRefused(ctx context.Context, req Request, id string, it IdentityEventItem) *Problem {
	params := map[string]any{"resource": "identity_event", "id": id, "reason": "object_gone", "fix": fixObjectGone}
	if book, p := s.ReadyIdentityEvents(); p == nil {
		if all, p := s.eventsOf(ctx, req, book); p == nil {
			for _, n := range all {
				if n.id == id {
					if outer, ok := outerMerge(n, all); ok {
						params["reason"], params["revert_first"] = "outer_merge_first", outer.id
					}
				}
			}
		}
	}
	return &Problem{Code: "conflict.state_not_allowed", Params: params}
}
