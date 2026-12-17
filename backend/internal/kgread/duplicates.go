package kgread

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The reads of the candidates for duplicates (ADR-0242 decision 5). A candidate is two objects, so it is seen by a caller who reads both of them: the caller's
// own read of the two objects (BatchGet, with its grants, its row scope and its grade cap) is the one judgement of it, and a candidate with an object that the
// caller cannot read is not in the list, not in the count and not a reason to say anything (a number of hidden candidates would say that the objects are there).

// DuplicateBook is what the reads of the candidates need of the place the candidates are kept.
type DuplicateBook interface {
	List(ctx context.Context, kg graph.KGID, f duplicates.Filter, after string, limit int) ([]duplicates.Candidate, error)
	Get(ctx context.Context, kg graph.KGID, id string) (duplicates.Candidate, bool, error)
	Count(ctx context.Context, kg graph.KGID, f duplicates.Filter, limit int) (int, error)
	State(ctx context.Context, kg graph.KGID) (duplicates.ScanState, error)
	AskRescan(ctx context.Context, kg graph.KGID, typeID string) error
}

const (
	// MaxDuplicatePage is the most candidates a page holds: two objects each, which is what one read of many objects takes.
	MaxDuplicatePage = 50
	// duplicateWindow is the most candidates one request looks at to fill a page for a caller whose reads are cut: a caller who sees few of them gets a short page and a
	// cursor, so a request never reads the whole table.
	duplicateWindow = 1000
	// duplicateChunk is how many candidates are judged by one read of their objects.
	duplicateChunk = 50
)

// ReadyDuplicates says whether the server keeps candidates; without it the routes answer server.unavailable.
func (s *Service) ReadyDuplicates() *Problem {
	if s.Duplicates == nil || s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "duplicates_not_served"}}
	}
	return nil
}

// DuplicateListInput is a list of the candidates of a KG: the filters by the names a caller knows, and where the page before it ended.
type DuplicateListInput struct {
	ObjectType, Verdict, State, SourceID, Evidence, ObjectID string
	MinScore                                                 float64
	Limit                                                    int
	AfterID                                                  string
	AfterScore                                               *float64
	// TotalCap is the most the total says (query.CapTotal).
	TotalCap int
}

// DuplicateItem is a candidate as a caller sees it: the objects it reads of the two (nil for one that is gone), and the name of the type.
type DuplicateItem struct {
	Candidate duplicates.Candidate
	TypeName  string
	Objects   [2]*query.GetData
	// Names are the last names of the two objects when they are gone, as the caller read them before they were retired.
	Names [2]string
	// Apply is how far the application of the decision about the pair is, when the book tells (the read of one candidate).
	Apply duplicates.ApplyView
	// KeyLines are the key lines of the merge of the pair, each with the object the split gives it to; none when the pair is not merged (the read of one candidate).
	KeyLines []duplicates.KeyLine
}

// DuplicateApplyReader is what a book that keeps how far the decisions are applied also gives.
type DuplicateApplyReader interface {
	ApplyOf(ctx context.Context, kg graph.KGID, ids ...string) (map[string]duplicates.ApplyView, error)
}

// DuplicateListData is a page of candidates. Next is where the page ends when there is more; Truncated says the window of one request ended before the page was
// full.
type DuplicateListData struct {
	Items         []DuplicateItem
	Total         int
	TotalRelation string
	Next          *DuplicatePosition
	Truncated     bool
}

// DuplicatePosition is the place in the list a cursor holds.
type DuplicatePosition struct {
	ID    string
	Score float64
}

// DuplicateList lists the candidates the caller sees, the likeliest first.
func (s *Service) DuplicateList(ctx context.Context, req Request, in DuplicateListInput) (Result[DuplicateListData], *Problem) {
	var zero Result[DuplicateListData]
	if p := s.ReadyDuplicates(); p != nil {
		return zero, p
	}
	whole, p := s.WholeKG(ctx, req)
	if p != nil {
		return zero, p
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return zero, p
	}
	f, p := s.duplicateFilter(in)
	if p != nil {
		return zero, p
	}
	r := &duplicateRead{s: s, req: req, kg: kg, f: f, whole: whole, limit: min(max(in.Limit, 1), MaxDuplicatePage), views: map[string]*query.GetData{}}
	if p := r.fill(ctx, in); p != nil {
		return zero, p
	}
	data, p := r.page(ctx, in)
	if p != nil {
		return zero, p
	}
	if data.Total, data.TotalRelation, p = r.total(ctx, in, len(data.Items), data.Next != nil); p != nil {
		return zero, p
	}
	meta := r.meta
	if meta == nil {
		meta = map[string]any{}
	}
	return Result[DuplicateListData]{Data: data, Meta: meta, Reads: r.reads, Count: len(data.Items)}, nil
}

// page makes the page of items of the candidates a read kept, with where the next page starts.
func (r *duplicateRead) page(ctx context.Context, in DuplicateListInput) (DuplicateListData, *Problem) {
	s := r.s
	data := DuplicateListData{TotalRelation: query.TotalEqual}
	more := len(r.kept) > r.limit
	if more {
		r.kept = r.kept[:r.limit]
	}
	for _, c := range r.kept {
		data.Items = append(data.Items, s.duplicateItem(c, r.views))
	}
	if p := s.completeItems(ctx, r.req, r.kg, data.Items); p != nil {
		return data, p
	}
	switch {
	case more:
		tail := r.kept[len(r.kept)-1]
		data.Next = &DuplicatePosition{ID: tail.ID, Score: tail.Score}
	case !r.exhausted:
		data.Next, data.Truncated = &DuplicatePosition{ID: r.last.ID, Score: r.last.Score}, true
	}
	return data, nil
}

// duplicateRead is one read of a page of candidates: what it asks and what it has found so far.
type duplicateRead struct {
	s     *Service
	req   Request
	kg    graph.KGID
	f     duplicates.Filter
	whole bool
	limit int

	kept      []duplicates.Candidate
	views     map[string]*query.GetData
	examined  int
	last      duplicates.Candidate
	exhausted bool
	meta      map[string]any
	reads     []access.TypeRead
}

// fill reads the candidates in chunks, with the objects of each as the caller reads them, until the page is full (one more than it holds, to know there is more), the list
// ends or the window of a request is used.
func (r *duplicateRead) fill(ctx context.Context, in DuplicateListInput) *Problem {
	after, scoreAfter := in.AfterID, in.AfterScore
	for len(r.kept) <= r.limit && r.examined < duplicateWindow {
		r.f.AfterScore = scoreAfter
		chunk := duplicateChunk
		if r.whole {
			chunk = r.limit + 1 - len(r.kept)
		}
		batch, err := r.s.Duplicates.List(ctx, r.kg, r.f, after, chunk)
		if err != nil {
			return r.s.Refuse(r.req, err)
		}
		if len(batch) == 0 {
			r.exhausted = true
			return nil
		}
		if p := r.take(ctx, batch); p != nil {
			return p
		}
		after, scoreAfter = r.last.ID, &r.last.Score
		if len(batch) < chunk {
			r.exhausted = true
			return nil
		}
	}
	return nil
}

// take reads the objects of a chunk of candidates and keeps those the caller sees both objects of (a caller who reads the whole KG sees every one).
func (r *duplicateRead) take(ctx context.Context, batch []duplicates.Candidate) *Problem {
	seen, meta, reads, p := r.s.readDuplicateObjects(ctx, r.req, batch, []string{query.IncludeLinkCounts})
	if p != nil {
		return p
	}
	if r.meta == nil {
		r.meta = meta
	}
	r.reads = append(r.reads, reads...)
	for id, v := range seen {
		r.views[id] = v
	}
	for _, c := range batch {
		r.examined++
		r.last = c
		if r.whole || r.views[c.A.String()] != nil && r.views[c.B.String()] != nil {
			r.kept = append(r.kept, c)
		}
		if len(r.kept) > r.limit {
			break
		}
	}
	return nil
}

// total is how many candidates the caller's filters match. A caller who reads the whole KG is counted by the store, up to the cap. For one whose reads are cut
// the store cannot tell which candidates it sees, so the total is what the page proved: exact on a first page that ends the list, at least that many otherwise.
func (r *duplicateRead) total(ctx context.Context, in DuplicateListInput, returned int, more bool) (int, string, *Problem) {
	if r.whole {
		f := r.f
		f.AfterScore = nil
		limit := in.TotalCap
		if limit <= 0 {
			limit = query.DefaultTotalCap
		}
		n, err := r.s.Duplicates.Count(ctx, r.kg, f, limit+1)
		if err != nil {
			return 0, "", r.s.Refuse(r.req, err)
		}
		total, relation := query.CapTotal(n, limit)
		return total, relation, nil
	}
	if in.AfterID == "" && !more {
		return returned, query.TotalEqual, nil
	}
	if more {
		returned++
	}
	return returned, query.TotalAtLeast, nil
}

// duplicateKG is the id of the KG of the request.
func (s *Service) duplicateKG(ctx context.Context, req Request) (graph.KGID, *Problem) {
	ref := req.KG
	if ref == "" {
		ref = graph.MainAlias
	}
	kg, err := s.KGs.GetKG(ctx, ref)
	if err != nil {
		return graph.KGID{}, s.Refuse(req, err)
	}
	return kg.ID, nil
}

// duplicateFilter turns the names of a request into the filter of the store.
func (s *Service) duplicateFilter(in DuplicateListInput) (duplicates.Filter, *Problem) {
	f := duplicates.Filter{Verdict: in.Verdict, MinScore: in.MinScore, State: in.State, Source: in.SourceID, Evidence: in.Evidence}
	if in.ObjectType != "" {
		t, ok := s.Registry.ObjectTypeByName(in.ObjectType)
		if !ok {
			return f, &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "object_type", "reason": "unknown_object_type"}}
		}
		f.Type = t.ID.String()
	}
	if in.ObjectID != "" {
		id, err := kernel.ParseID[graph.ObjectKind](in.ObjectID)
		if err != nil {
			return f, &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "object_id", "reason": "not_an_object_id"}}
		}
		f.Object = id
	}
	return f, nil
}

// readDuplicateObjects reads the objects of the candidates as the caller: the ones it may read come back, the others do not.
func (s *Service) readDuplicateObjects(ctx context.Context, req Request, cs []duplicates.Candidate, include []string) (map[string]*query.GetData, map[string]any, []access.TypeRead, *Problem) {
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.A.String(), c.B.String())
	}
	out := map[string]*query.GetData{}
	var meta map[string]any
	var reads []access.TypeRead
	for len(ids) > 0 {
		n := min(len(ids), query.MaxBatchGet)
		res, p := s.BatchGetExact(ctx, req, query.BatchGetInput{Common: query.Common{KG: req.KG}, ObjectIDs: ids[:n], Include: include})
		if p != nil {
			return nil, nil, nil, p
		}
		for i := range res.Data.Items {
			it := res.Data.Items[i]
			out[it.Object.ObjectID] = &it
		}
		if meta == nil {
			meta = duplicateMeta(res.Meta)
		}
		reads = append(reads, res.Reads...)
		ids = ids[n:]
	}
	return out, meta, reads, nil
}

// duplicateMeta keeps of the meta of a read of the objects what holds for the candidates too: the state of the KG it was read at and how it was served. The counts of
// what was hidden and of the evidence are of the objects of one read and say nothing of the candidates, so they are left out.
func duplicateMeta(src map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"as_of", "served_by", "warnings", "model_limits"} {
		if v, ok := src[k]; ok {
			out[k] = v
		}
	}
	return out
}

func (s *Service) duplicateItem(c duplicates.Candidate, views map[string]*query.GetData) DuplicateItem {
	it := DuplicateItem{Candidate: c, Objects: [2]*query.GetData{views[c.A.String()], views[c.B.String()]}}
	if id, err := kernel.ParseID[model.ObjectTypeKind](c.Type); err == nil {
		if t, ok := s.Registry.ObjectType(id); ok {
			it.TypeName = t.Name
		}
	}
	return it
}

// DuplicateGet reads one candidate with the two objects as the caller reads them. A candidate that is not there and one with an object the caller cannot read
// answer the same.
func (s *Service) DuplicateGet(ctx context.Context, req Request, id string) (Result[DuplicateItem], *Problem) {
	var zero Result[DuplicateItem]
	if p := s.ReadyDuplicates(); p != nil {
		return zero, p
	}
	whole, p := s.WholeKG(ctx, req)
	if p != nil {
		return zero, p
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return zero, p
	}
	c, found, err := s.Duplicates.Get(ctx, kg, id)
	if err != nil {
		return zero, s.Refuse(req, err)
	}
	if !found {
		return zero, NotFound("duplicate_candidate", id)
	}
	views, meta, reads, p := s.readDuplicateObjects(ctx, req, []duplicates.Candidate{c}, []string{query.IncludeAttributes, query.IncludeLinkCounts, query.IncludeProvenance})
	if p != nil {
		return zero, p
	}
	if !whole && (views[c.A.String()] == nil || views[c.B.String()] == nil) {
		return zero, NotFound("duplicate_candidate", id)
	}
	items := []DuplicateItem{s.duplicateItem(c, views)}
	if p := s.completeItems(ctx, req, kg, items); p != nil {
		return zero, p
	}
	var lines *Problem
	if items[0].KeyLines, lines = s.mergeKeyLines(ctx, req, items[0].Candidate); lines != nil {
		return zero, lines
	}
	return Result[DuplicateItem]{Data: items[0], Meta: meta, Reads: reads, Count: 1}, nil
}

// completeItems gives the candidates what the list and the read of one have besides their objects: how far the application of the decision is, and the last name of an object that
// is gone.
func (s *Service) completeItems(ctx context.Context, req Request, kg graph.KGID, items []DuplicateItem) *Problem {
	if ar, ok := s.Duplicates.(DuplicateApplyReader); ok && len(items) > 0 {
		ids := make([]string, len(items))
		for i := range items {
			ids[i] = items[i].Candidate.ID
		}
		applied, err := ar.ApplyOf(ctx, kg, ids...)
		if err != nil {
			return s.Refuse(req, err)
		}
		for i := range items {
			items[i].Apply = applied[items[i].Candidate.ID]
		}
	}
	return s.nameGone(ctx, req, kg, items)
}

// nameGone gives the objects of the candidates that are retired the name they had before the merge that retired them, as the caller reads it. It reads nothing when no object is
// gone or the server keeps no history of identity.
func (s *Service) nameGone(ctx context.Context, req Request, kg graph.KGID, items []DuplicateItem) *Problem {
	var events []graph.IdentityEvent
	read := false
	for i := range items {
		for end, id := range []graph.ObjectID{items[i].Candidate.A, items[i].Candidate.B} {
			if items[i].Objects[end] != nil {
				continue
			}
			if !read {
				read = true
				book, p := s.ReadyIdentityEvents()
				if p != nil {
					return nil
				}
				var err error
				if events, err = book.IdentityEvents(ctx, kg); err != nil {
					return s.Refuse(req, err)
				}
			}
			if ev, ok := lastMergeOf(events, id); ok {
				if before := s.readBefore(ctx, req, ev); before != nil {
					items[i].Names[end] = before.Object.DisplayName
				}
			}
		}
	}
	return nil
}

// lastMergeOf is the newest merge that retired the object.
func lastMergeOf(events []graph.IdentityEvent, id graph.ObjectID) (graph.IdentityEvent, bool) {
	var found graph.IdentityEvent
	ok := false
	for _, e := range events {
		if e.Kind == graph.EventMerge && e.Retired == id && (!ok || e.Seq > found.Seq) {
			found, ok = e, true
		}
	}
	return found, ok
}

// DuplicateScanData is where the scan of a KG is. A caller whose reads are cut is told how far the scan is and when it last ran, not what it found: the numbers
// count objects of the whole KG (Detail false).
type DuplicateScanData struct {
	Watermark, Behind, Passes int64
	LastPass                  time.Time
	Detail                    bool
	State                     duplicates.ScanState
	CapReached                []string
}

// DuplicateScan answers how far the scan of the KG is.
func (s *Service) DuplicateScan(ctx context.Context, req Request) (Result[DuplicateScanData], *Problem) {
	var zero Result[DuplicateScanData]
	if p := s.ReadyDuplicates(); p != nil {
		return zero, p
	}
	whole, p := s.WholeKG(ctx, req)
	if p != nil {
		return zero, p
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return zero, p
	}
	st, err := s.Duplicates.State(ctx, kg)
	if err != nil {
		return zero, s.Refuse(req, err)
	}
	head, err := s.KGs.Head(ctx, kg)
	if err != nil {
		return zero, s.Refuse(req, err)
	}
	d := DuplicateScanData{Watermark: st.Watermark, Behind: max(0, head.AppliedSeq-st.Watermark), Passes: st.Passes, LastPass: st.Last.At, Detail: whole}
	if whole {
		d.State, d.CapReached = st, st.CapReached
	}
	return Result[DuplicateScanData]{Data: d, Meta: map[string]any{}, Count: 1}, nil
}

// DuplicateRescan asks for the scan of a type from its first object. Who may ask is the route's (operator); the type must be one of the model.
func (s *Service) DuplicateRescan(ctx context.Context, req Request, objectType string) *Problem {
	if p := s.ReadyDuplicates(); p != nil {
		return p
	}
	if _, p := s.seen(ctx, req.Subject, req.KG); p != nil {
		return p
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return p
	}
	t, ok := s.Registry.ObjectTypeByName(objectType)
	if !ok {
		return &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "object_type", "reason": "unknown_object_type"}}
	}
	if err := s.Duplicates.AskRescan(ctx, kg, t.ID.String()); err != nil {
		return s.Refuse(req, err)
	}
	return nil
}
