package kgread

import (
	"context"
	"strings"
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
	limit := min(max(in.Limit, 1), MaxDuplicatePage)
	res := Result[DuplicateListData]{Meta: map[string]any{}}
	after, scoreAfter := in.AfterID, in.AfterScore
	var kept []duplicates.Candidate
	var views map[string]*query.GetData
	var examined int
	var last duplicates.Candidate
	exhausted := false
	for len(kept) <= limit && examined < duplicateWindow {
		f.AfterScore = scoreAfter
		chunk := duplicateChunk
		if whole {
			chunk = limit + 1 - len(kept)
		}
		batch, err := s.Duplicates.List(ctx, kg, f, after, chunk)
		if err != nil {
			return zero, s.Refuse(req, err)
		}
		if len(batch) == 0 {
			exhausted = true
			break
		}
		seen, meta, reads, p := s.readDuplicateObjects(ctx, req, batch, []string{query.IncludeLinkCounts})
		if p != nil {
			return zero, p
		}
		if views == nil {
			views = map[string]*query.GetData{}
			res.Meta = meta
		}
		res.Reads = append(res.Reads, reads...)
		for id, v := range seen {
			views[id] = v
		}
		for _, c := range batch {
			examined++
			last = c
			if whole || views[c.A.String()] != nil && views[c.B.String()] != nil {
				kept = append(kept, c)
			}
			if len(kept) > limit {
				break
			}
		}
		after, scoreAfter = last.ID, &last.Score
		if len(batch) < chunk {
			exhausted = true
			break
		}
	}
	data := DuplicateListData{TotalRelation: query.TotalEqual}
	more := len(kept) > limit
	if more {
		kept = kept[:limit]
	}
	for _, c := range kept {
		data.Items = append(data.Items, s.duplicateItem(c, views))
	}
	switch {
	case more:
		tail := kept[len(kept)-1]
		data.Next = &DuplicatePosition{ID: tail.ID, Score: tail.Score}
	case !exhausted:
		data.Next, data.Truncated = &DuplicatePosition{ID: last.ID, Score: last.Score}, true
	}
	if data.Total, data.TotalRelation, p = s.duplicateTotal(ctx, req, kg, f, in, whole, len(data.Items), data.Next != nil); p != nil {
		return zero, p
	}
	res.Data, res.Count = data, len(data.Items)
	return res, nil
}

// duplicateTotal is how many candidates the caller's filters match. A caller who reads the whole KG is counted by the store, up to the cap. For one whose reads are cut
// the store cannot tell which candidates it sees, so the total is what the page proved: exact on a first page that ends the list, at least that many otherwise.
func (s *Service) duplicateTotal(ctx context.Context, req Request, kg graph.KGID, f duplicates.Filter, in DuplicateListInput, whole bool, returned int, more bool) (int, string, *Problem) {
	if whole {
		f.AfterScore = nil
		limit := in.TotalCap
		if limit <= 0 {
			limit = query.DefaultTotalCap
		}
		n, err := s.Duplicates.Count(ctx, kg, f, limit+1)
		if err != nil {
			return 0, "", s.Refuse(req, err)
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
		res, p := s.BatchGet(ctx, req, query.BatchGetInput{Common: query.Common{KG: req.KG}, ObjectIDs: ids[:n], Include: include})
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
	return Result[DuplicateItem]{Data: s.duplicateItem(c, views), Meta: meta, Reads: reads, Count: 1}, nil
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

// EvidenceValues are the values the evidence of a candidate has on its two objects, as the caller reads them: a value above the caller's grade is masked. The scan keeps
// only the hash of a value, so the value is read again from the objects; a name that is not a sign of the judge of the type has no property to read.
func (s *Service) EvidenceValues(it DuplicateItem, name string) []map[string]any {
	tid, err := kernel.ParseID[model.ObjectTypeKind](it.Candidate.Type)
	if err != nil {
		return []map[string]any{}
	}
	j, ok := s.Registry.IdentityJudgeOf(tid)
	if !ok {
		return []map[string]any{}
	}
	var props []string
	for _, ev := range j.Evidence {
		if ev.ID != name {
			continue
		}
		for _, key := range ev.Keys {
			for _, part := range strings.Split(key, "+") {
				if pid, err := kernel.ParseID[model.PropertyKind](part); err == nil {
					if ref, ok := s.Registry.Property(pid); ok {
						props = append(props, ref.Property.Name)
					}
				}
			}
		}
	}
	out := []map[string]any{}
	for i, o := range it.Objects {
		if o == nil {
			continue
		}
		id := it.Candidate.A.String()
		if i == 1 {
			id = it.Candidate.B.String()
		}
		for _, a := range o.Attributes {
			for _, p := range props {
				if a.Name != p {
					continue
				}
				v := map[string]any{"object_id": id, "attribute": a.Name}
				if a.Masked {
					v["masked"] = true
				} else {
					v["value"] = a.Value
				}
				out = append(out, v)
			}
		}
	}
	return out
}
